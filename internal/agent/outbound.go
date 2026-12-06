package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"localaiserver/internal/tunnel"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// RunOutbound serves inference through outbound polling only (no listening socket); each worker handles one task at a time.
func (r *Runner) RunOutbound(ctx context.Context, onError func(error)) {
	r.mu.RLock()
	capacity := r.state.Identity.Node.Capacity
	r.mu.RUnlock()
	var wg sync.WaitGroup
	for i := 0; i < capacity; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); r.pollLoop(ctx, onError) }()
	}
	wg.Wait()
}

// gatewayClient builds a mutual-TLS client without request timeout and returns it with the gateway origin.
func (r *Runner) gatewayClient() (*http.Client, string, error) {
	r.mu.RLock()
	state, pair := r.state, r.pair
	r.mu.RUnlock()
	c, err := client([]byte(state.Identity.CA), &pair)
	if err != nil {
		return nil, "", err
	}
	c.Timeout = 0
	return c, state.Gateway, nil
}

// pollLoop polls until ctx ends, backing off 2 seconds after a failed poll.
func (r *Runner) pollLoop(ctx context.Context, onError func(error)) {
	for ctx.Err() == nil {
		err := r.pollOnce(ctx)
		if err != nil && ctx.Err() == nil {
			onError(err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
}

// pollOnce fetches at most one task, runs it on the engine and uploads the result.
func (r *Runner) pollOnce(ctx context.Context) error {
	c, base, err := r.gatewayClient()
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	task, err := fetchTask(ctx, c, base)
	if err != nil || task == nil {
		return err
	}
	workCtx, stop := context.WithTimeout(ctx, time.Hour)
	defer stop()
	watchDone := make(chan struct{})
	defer func() { stop(); <-watchDone }()
	go func() {
		defer close(watchDone)
		watchCancel(workCtx, stop, c, base, task.ID)
	}()
	status, contentType, body := r.runTask(workCtx, *task)
	defer body.Close()
	return uploadResult(workCtx, c, base, task.ID, status, contentType, body)
}

// fetchTask long-polls for a task; it returns nil without error when none is queued.
func fetchTask(ctx context.Context, c *http.Client, base string) (*tunnel.Task, error) {
	pollCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(pollCtx, "GET", base+"/internal/tasks", nil)
	resp, err := c.Do(req)
	if err != nil {
		return nil, errors.New("outbound_connection_failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 204 {
		return nil, nil
	}
	if resp.StatusCode != 200 {
		return nil, errors.New("outbound_request_rejected")
	}
	var task tunnel.Task
	err = json.NewDecoder(io.LimitReader(resp.Body, 24<<20)).Decode(&task)
	if err != nil || len(task.ID) != 32 || len(task.Body) > 16<<20 {
		return nil, errors.New("outbound_invalid_task")
	}
	// An older gateway sends no Path; that always meant chat completions.
	if task.Path == "" {
		task.Path = "/v1/chat/completions"
	}
	return &task, nil
}

// watchCancel long-polls the cancel endpoint so a client disconnect stops the engine request via stop.
func watchCancel(workCtx context.Context, stop context.CancelFunc, c *http.Client, base, id string) {
	for workCtx.Err() == nil {
		watchCtx, end := context.WithTimeout(workCtx, 20*time.Second)
		q, _ := http.NewRequestWithContext(watchCtx, "GET", base+"/internal/tasks/"+id+"/cancel", nil)
		reply, e := c.Do(q)
		if e != nil {
			end()
			stop()
			return
		}
		reply.Body.Close()
		end()
		if reply.StatusCode != 204 {
			stop()
			return
		}
	}
}

// runTask forwards the task to the engine and returns the status, content type and body to upload.
func (r *Runner) runTask(ctx context.Context, task tunnel.Task) (int, string, io.ReadCloser) {
	if !task.Valid() {
		// Post a 400 result instead of returning silently, so the gateway job does not hang until its timeout.
		return 400, "application/json", io.NopCloser(bytes.NewBufferString(`{"error":"invalid_task"}`))
	}
	output, err := r.forwardTask(ctx, task)
	if code := loadErrorCode(err); code != "" {
		return 503, "application/json", io.NopCloser(bytes.NewBufferString(`{"error":"` + code + `"}`))
	}
	if err != nil {
		return 502, "application/json", io.NopCloser(bytes.NewBufferString(`{"error":"engine_unavailable"}`))
	}
	return output.StatusCode, output.Header.Get("Content-Type"), output.Body
}

func uploadResult(ctx context.Context, c *http.Client, base, id string, status int, contentType string, body io.Reader) error {
	upload, _ := http.NewRequestWithContext(ctx, "POST", base+"/internal/tasks/"+id+"/result", body)
	upload.Header.Set("X-Inference-Status", strconv.Itoa(status))
	upload.Header.Set("Content-Type", contentType)
	result, err := c.Do(upload)
	if err != nil {
		return errors.New("outbound_result_interrupted")
	}
	defer result.Body.Close()
	if result.StatusCode != 204 {
		return errors.New("outbound_result_rejected")
	}
	return nil
}
