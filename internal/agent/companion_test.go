package agent

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"testing"

	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

const testGiB = 1 << 30

// plannedRun plans one engine start the way startEngine does and returns the resulting run.
func plannedRun(t *testing.T, m *ModelManager, p management.Plan) *engineRun {
	t.Helper()
	overrides := engine.Overrides{Slots: p.Slots, CtxPerSlot: p.CtxPerSlot, ForceCPU: p.GPU == "cpu"}
	if p.Model.Embedding {
		overrides = embeddingOverrides(overrides)
	}
	run, _, ok := m.beginRun(context.Background(), p, "", overrides)
	if !ok {
		t.Fatal("run not started")
	}
	t.Cleanup(run.cancel)
	return run
}

// newPlanner builds a manager for planning tests; its engine is never started.
func newPlanner(t *testing.T, engineURL string, reserved uint64, hw Hardware) *ModelManager {
	t.Helper()
	m := NewModelManager(t.TempDir(), "", engineURL, "a", 0, withDetect(func() Hardware { return hw }), WithReservedRAM(reserved))
	t.Cleanup(m.Close)
	return m
}

func portOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func TestEmbeddingCompanionPlan(t *testing.T) {
	hw := Hardware{RAMBytes: 16 * testGiB, PhysicalCores: 8, Backend: engine.BackendCPU}
	chatURL := freeEngineURL(t)
	embedURL, err := OffsetEngineURL(chatURL, CompanionPortOffset)
	if err != nil {
		t.Fatal(err)
	}
	if portOf(t, chatURL) == portOf(t, embedURL) {
		t.Fatal("embedding engine shares the chat engine port")
	}
	chat := newPlanner(t, chatURL, 2*testGiB, hw)
	embed := newPlanner(t, embedURL, 0, hw)

	cp := management.Plan{Generation: "c", Action: "start", Model: management.Model{Size: 10 * testGiB}}
	ep := management.Plan{Generation: "e", Action: "start", Model: management.Model{Size: testGiB / 2, Embedding: true}}
	chatRun, embedRun := plannedRun(t, chat, cp), plannedRun(t, embed, ep)

	if chatRun.profile.Embedding || !embedRun.profile.Embedding {
		t.Fatal("only the embedding profile may be an embedding engine")
	}
	if chatRun.profile.Constrained {
		t.Fatalf("chat model plus reserve still fits 16 GiB: %+v", chatRun.profile)
	}
	e := embedRun.profile
	if e.GPU != "cpu" || e.Threads != embeddingThreads || e.Slots != embeddingSlots || e.CtxPerSlot != embeddingCtxPerSlot {
		t.Fatalf("embedding profile not small: %+v", e)
	}
	args := engine.Args(e, "m.gguf", "local-embedding-gguf", "127.0.0.1", portOf(t, embedURL))
	for _, want := range []string{"--embeddings", strconv.Itoa(embeddingSlots * embeddingCtxPerSlot), portOf(t, embedURL)} {
		if !slices.Contains(args, want) {
			t.Fatalf("missing %s in %v", want, args)
		}
	}
}

func TestReservedRAMShrinksChatPlan(t *testing.T) {
	hw := Hardware{RAMBytes: 14 * testGiB, PhysicalCores: 8, Backend: engine.BackendCPU}
	p := management.Plan{Generation: "c", Action: "start", Model: management.Model{Size: 10 * testGiB}}
	free := plannedRun(t, newPlanner(t, freeEngineURL(t), 0, hw), p)
	reserved := plannedRun(t, newPlanner(t, freeEngineURL(t), 3*testGiB, hw), p)
	if free.profile.Constrained || !reserved.profile.Constrained {
		t.Fatalf("reserve must tip a 14 GiB host into constrained: free=%v reserved=%v", free.profile.Constrained, reserved.profile.Constrained)
	}
}

func TestEmbeddingOverridesKeepOperatorChoiceAndTrainCtx(t *testing.T) {
	o := embeddingOverrides(engine.Overrides{Slots: 4, CtxPerSlot: 1024})
	if o.Slots != 4 || o.CtxPerSlot != 1024 || !o.ForceCPU {
		t.Fatalf("%+v", o)
	}
	o = embeddingOverrides(engine.Overrides{Model: &engine.ModelMeta{TrainCtx: 512}, MaxSlots: 1})
	if o.Slots != 1 || o.CtxPerSlot != 512 {
		t.Fatalf("%+v", o)
	}
}
