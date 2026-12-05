package control_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"localaiserver/internal/config"
	"localaiserver/internal/control"
)

func TestJoinCheckReportsUnusedTokenWithoutConsumingIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	token := "jt_" + strings.Repeat("a", 64)
	f.grant(config.Node{ID: "node-01", Model: "chat", Revision: "r", Capacity: 1}, token, time.Now().Add(time.Minute))
	post := func(tok string) int {
		res, err := f.client.Post(f.server.URL+"/internal/join/check", "application/json", strings.NewReader(`{"token":"`+tok+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	first, second := post(token), post(token)
	if first != http.StatusOK || second != http.StatusOK {
		t.Fatal("unused token must stay valid across checks")
	}
	if post("jt_"+strings.Repeat("b", 64)) != http.StatusUnauthorized {
		t.Fatal("unknown token accepted")
	}
	if _, _, err := f.store.Join(context.Background(), control.TokenHash(token), func(config.Node) (string, string, error) {
		return "cert", "fp", nil
	}); err != nil {
		t.Fatal(err)
	}
	if post(token) != http.StatusUnauthorized {
		t.Fatal("consumed token accepted")
	}
}
