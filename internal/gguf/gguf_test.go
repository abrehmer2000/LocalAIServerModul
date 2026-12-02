package gguf

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

type builder struct{ bytes.Buffer }

func (b *builder) u32(v uint32) { binary.Write(b, binary.LittleEndian, v) }
func (b *builder) u64(v uint64) { binary.Write(b, binary.LittleEndian, v) }
func (b *builder) str(s string) { b.u64(uint64(len(s))); b.WriteString(s) }
func (b *builder) kvU32(k string, v uint32) {
	b.str(k)
	b.u32(tU32)
	b.u32(v)
}
func (b *builder) kvStr(k, v string) {
	b.str(k)
	b.u32(tString)
	b.str(v)
}

func synth(version uint32, n uint64, kvs func(*builder)) []byte {
	var b builder
	b.WriteString("GGUF")
	b.u32(version)
	b.u64(7) // tensors (never read)
	b.u64(n)
	kvs(&b)
	return b.Bytes()
}

func TestReadSynthetic(t *testing.T) {
	for _, ver := range []uint32{2, 3} {
		data := synth(ver, 9, func(b *builder) {
			b.kvStr("general.architecture", "llama")
			b.str("tokenizer.ggml.tokens") // skipped string array
			b.u32(tArray)
			b.u32(tString)
			b.u64(3)
			b.str("a")
			b.str("bb")
			b.str("")
			b.str("tokenizer.ggml.scores") // skipped float array
			b.u32(tArray)
			b.u32(tF32)
			b.u64(2)
			b.u32(0)
			b.u32(0)
			b.kvU32("llama.block_count", 12)
			b.kvU32("llama.embedding_length", 768)
			b.kvU32("llama.context_length", 2048)
			b.kvU32("llama.attention.head_count", 16)
			b.kvU32("llama.attention.head_count_kv", 4)
			b.kvU32("other.block_count", 99)
		})
		m, err := Read(bytes.NewReader(data))
		if err != nil {
			t.Fatal(ver, err)
		}
		if m.Architecture != "llama" || m.BlockCount != 12 || m.EmbeddingLength != 768 || m.ContextLength != 2048 || m.HeadCount != 16 ||
			m.HeadCountKV != 4 {
			t.Fatalf("%+v", m)
		}
		k, v, ok := m.HeadDims()
		if !ok || k != 48 || v != 48 || m.QuantizableKV() {
			t.Fatal("head dim 48 must not allow quantised KV", k, v)
		}
		// 12 layers * 4 kv heads * (48+48)
		if e, ok := m.KVElementsPerToken(); !ok || e != 12*4*96 {
			t.Fatal(e)
		}
	}
}

func TestExplicitKeyLengthAndArrays(t *testing.T) {
	data := synth(3, 7, func(b *builder) {
		b.kvStr("general.architecture", "x")
		b.kvU32("x.block_count", 2)
		b.kvU32("x.embedding_length", 100)
		b.kvU32("x.attention.head_count", 4)
		b.kvU32("x.attention.key_length", 64)
		b.kvU32("x.attention.value_length", 64)
		b.str("x.attention.head_count_kv")
		b.u32(tArray)
		b.u32(tU32)
		b.u64(2)
		b.u32(1)
		b.u32(3)
	})
	m, err := Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if !m.QuantizableKV() {
		t.Fatal("64/64 is quantizable")
	}
	if e, ok := m.KVElementsPerToken(); !ok || e != (1+3)*128 {
		t.Fatal(e)
	}
}

func TestRejectsInvalid(t *testing.T) {
	good := synth(3, 1, func(b *builder) { b.kvStr("general.architecture", "llama") })
	if _, err := Read(bytes.NewReader(good)); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"magic":     append([]byte("GGUX"), good[4:]...),
		"version":   synth(1, 0, func(*builder) {}),
		"truncated": good[:len(good)-3],
		"empty":     nil,
		"kv count":  synth(3, 1<<40, func(*builder) {}),
		"no arch":   synth(3, 1, func(b *builder) { b.kvU32("llama.block_count", 1) }),
		"huge string": synth(3, 1, func(b *builder) {
			b.str("general.architecture")
			b.u32(tString)
			b.u64(1 << 40)
		}),
		"huge array": synth(3, 1, func(b *builder) {
			b.str("k")
			b.u32(tArray)
			b.u32(tU32)
			b.u64(1 << 40)
		}),
		"bad type": synth(3, 1, func(b *builder) {
			b.str("k")
			b.u32(99)
		}),
	}
	for name, data := range cases {
		if _, err := Read(bytes.NewReader(data)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestRealModel(t *testing.T) {
	path := os.Getenv("KIB_REAL_MODEL")
	if path == "" {
		t.Skip("KIB_REAL_MODEL not set")
	}
	m, err := ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", m)
	if k, _, ok := m.HeadDims(); !ok || k != 48 || m.QuantizableKV() {
		t.Fatalf("expected head dim 48, got %d", k)
	}
}
