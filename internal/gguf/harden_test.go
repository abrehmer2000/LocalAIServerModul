package gguf

import (
	"bufio"
	"bytes"
	"testing"
)

func kvI32(b *builder, k string, v int32) {
	b.str(k)
	b.u32(tI32)
	b.u32(uint32(v))
}

func kvArr(b *builder, k string, et uint32, vals ...uint32) {
	b.str(k)
	b.u32(tArray)
	b.u32(et)
	b.u64(uint64(len(vals)))
	for _, v := range vals {
		b.u32(v)
	}
}

func overflowRepro() []byte {
	return synth(3, 7, func(b *builder) {
		b.kvStr("general.architecture", "x")
		b.kvU32("x.block_count", 1<<23)
		b.kvU32("x.attention.head_count", 1<<23)
		b.kvU32("x.attention.head_count_kv", 1<<23)
		b.kvU32("x.attention.key_length", 128)
		b.kvU32("x.attention.value_length", 128)
		b.kvU32("x.context_length", 1<<14)
	})
}

func TestOverflowValuesAreUnknown(t *testing.T) {
	m, err := Read(bytes.NewReader(overflowRepro()))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := m.KVElementsPerToken(); ok || e != 0 {
		t.Fatalf("got %d %v", e, ok)
	}
}

func TestNegativeValuesRejected(t *testing.T) {
	data := synth(3, 5, func(b *builder) {
		b.kvStr("general.architecture", "x")
		kvI32(b, "x.block_count", -2)
		b.kvU32("x.embedding_length", 128)
		b.kvU32("x.attention.head_count", 4)
		kvArr(b, "x.attention.head_count_kv", tI32, 2, 0xFFFFFFFF)
	})
	m, err := Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.KVElementsPerToken(); ok || m.BlockCount != 0 || m.HeadCountKV != 0 {
		t.Fatalf("negative accepted: %+v", m)
	}
	data = synth(3, 5, func(b *builder) {
		b.kvStr("general.architecture", "x")
		b.kvU32("x.block_count", 2)
		b.kvU32("x.embedding_length", 128)
		b.kvU32("x.attention.head_count", 4)
		kvArr(b, "x.attention.head_count_kv", tI32, 2, 0xFFFFFFFF)
	})
	m, _ = Read(bytes.NewReader(data))
	if _, ok := m.KVElementsPerToken(); ok || m.headCountKVLayers != nil {
		t.Fatalf("negative per-layer accepted: %+v", m)
	}
}

func TestArrayKeepingRestricted(t *testing.T) {
	raw := append([]byte{tU32, 0, 0, 0, 4, 0, 0, 0, 0, 0, 0, 0}, make([]byte, 16)...)
	newR := func() *reader { return &reader{r: bufio.NewReader(bytes.NewReader(raw)), left: 1 << 20} }
	kept := map[string][]int{}
	budget := 3
	newR().array("x.attention.head_count", "x", kept, &budget)
	if len(kept) != 0 || budget != 3 {
		t.Fatalf("kept over budget: %v %d", kept, budget)
	}
	budget = 100
	newR().array("evil.attention.head_count", "x", kept, &budget)
	newR().array("x.attention.head_count", "", kept, &budget)
	if len(kept) != 0 {
		t.Fatal("kept foreign key or unknown arch")
	}
	newR().array("x.attention.head_count", "x", kept, &budget)
	if len(kept) != 1 || budget != 96 {
		t.Fatalf("expected keep: %v %d", kept, budget)
	}
}

func FuzzRead(f *testing.F) {
	f.Add(synth(3, 7, func(b *builder) {
		b.kvStr("general.architecture", "x")
		b.kvU32("x.block_count", 2)
		b.kvU32("x.embedding_length", 128)
		b.kvU32("x.context_length", 4096)
		b.kvU32("x.attention.head_count", 4)
		kvArr(b, "x.attention.head_count_kv", tU32, 1, 3)
		b.kvU32("x.attention.key_length", 32)
	}))
	f.Add(overflowRepro())
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := Read(bytes.NewReader(data))
		if err != nil {
			return
		}
		if e, ok := m.KVElementsPerToken(); ok && e <= 0 {
			t.Fatalf("ok with %d", e)
		}
		m.QuantizableKV()
	})
}
