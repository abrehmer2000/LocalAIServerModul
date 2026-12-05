// Package gguf is a small, bounded, read-only reader for the metadata header of GGUF model files
// (versions 2 and 3). It reads the header and the key/value section only; tensor info and tensor data
// are never touched. Every count and length is limited so a hostile or corrupt file cannot make the
// reader allocate or read without bound.
package gguf

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"strings"
)

// Limits applied while reading.
const (
	maxKV          = 1 << 16   // metadata entries
	maxKeyLen      = 1 << 10   // bytes in a key
	maxStringLen   = 1 << 20   // bytes in a string value we keep
	maxSkipString  = 1 << 24   // bytes in a string we only skip (tokenizer entries)
	maxArrayLen    = 1 << 24   // elements in an array
	maxKeptArray   = 1 << 12   // numeric array elements kept (per-layer head counts)
	maxHeaderBytes = 256 << 20 // total bytes the reader may consume
	maxKeptTotal   = 64 << 10  // numeric array elements kept across the whole file

	// Plausibility bounds; values outside are treated as unknown (zero).
	maxLayers  = 4096
	maxHeads   = 4096
	maxHeadDim = 65536
	maxContext = 1 << 24
	maxEmbed   = 1 << 20
)

// ErrInvalid is returned for files that are not GGUF, are unsupported, or exceed a limit.
var ErrInvalid = errors.New("gguf: invalid or unsupported file")

// Metadata is the subset of GGUF metadata needed to size an engine launch. Zero means "absent".
type Metadata struct {
	Architecture    string
	BlockCount      int
	EmbeddingLength int
	ContextLength   int
	HeadCount       int
	HeadCountKV     int
	KeyLength       int // attention.key_length (head dimension of keys)
	ValueLength     int // attention.value_length
	PoolingType     int // <arch>.pooling_type: 1 mean, 2 cls, 3 last, 4 rank; 0 = absent or none

	// Per-layer KV head counts when the file stores them as an array (rare, e.g. hybrid models).
	headCountKVLayers []int
	kvInvalid         bool // a per-layer KV head array was present but unusable
}

// ReadFile reads the metadata of the GGUF file at path.
func ReadFile(path string) (Metadata, error) {
	f, err := os.Open(path)
	if err != nil {
		return Metadata{}, err
	}
	defer f.Close()
	return Read(f)
}

type reader struct {
	r    *bufio.Reader
	left int64
	err  error
}

func (r *reader) fail(format string, a ...any) {
	if r.err == nil {
		r.err = fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
	}
}

func (r *reader) take(n int64) bool {
	if r.err != nil {
		return false
	}
	if n < 0 || n > r.left {
		r.fail("header too large")
		return false
	}
	r.left -= n
	return true
}

func (r *reader) read(p []byte) {
	if !r.take(int64(len(p))) {
		return
	}
	if _, err := io.ReadFull(r.r, p); err != nil {
		r.fail("%v", err)
	}
}

func (r *reader) u32() uint32 {
	var b [4]byte
	r.read(b[:])
	return binary.LittleEndian.Uint32(b[:])
}

func (r *reader) u64() uint64 {
	var b [8]byte
	r.read(b[:])
	return binary.LittleEndian.Uint64(b[:])
}

func (r *reader) skip(n uint64) {
	if n > maxHeaderBytes || !r.take(int64(n)) {
		r.fail("skip too large")
		return
	}
	if _, err := r.r.Discard(int(n)); err != nil {
		r.fail("%v", err)
	}
}

func (r *reader) str(limit uint64) string {
	n := r.u64()
	if r.err != nil {
		return ""
	}
	if n > limit {
		r.fail("string too long")
		return ""
	}
	b := make([]byte, n)
	r.read(b)
	return string(b)
}

func (r *reader) skipStr() {
	n := r.u64()
	if r.err == nil && n > maxSkipString {
		r.fail("string too long")
		return
	}
	r.skip(n)
}

// GGUF value types.
const (
	tU8 = iota
	tI8
	tU16
	tI16
	tU32
	tI32
	tF32
	tBool
	tString
	tArray
	tU64
	tI64
	tF64
)

func fixedSize(t uint32) uint64 {
	switch t {
	case tU8, tI8, tBool:
		return 1
	case tU16, tI16:
		return 2
	case tU32, tI32, tF32:
		return 4
	case tU64, tI64, tF64:
		return 8
	}
	return 0
}

// scalar reads a fixed-size or string value. Integers are returned as int64 (isInt=false for floats,
// strings and values that do not fit an int32).
func (r *reader) scalar(t uint32) (n int64, s string, isInt bool) {
	switch t {
	case tU8, tI8, tBool:
		var b [1]byte
		r.read(b[:])
		if t == tI8 {
			return int64(int8(b[0])), "", b[0] < 0x80
		}
		return int64(b[0]), "", true
	case tU16, tI16:
		var b [2]byte
		r.read(b[:])
		v := binary.LittleEndian.Uint16(b[:])
		if t == tI16 {
			return int64(int16(v)), "", v < 0x8000
		}
		return int64(v), "", true
	case tU32:
		return int64(r.u32()), "", true
	case tI32:
		v := int32(r.u32())
		return int64(v), "", v >= 0
	case tU64, tI64:
		v := r.u64()
		if v > math.MaxInt32 { // also catches negative I64
			return 0, "", false
		}
		return int64(v), "", true
	case tF32, tF64:
		r.skip(fixedSize(t))
		return 0, "", false
	case tString:
		return 0, r.str(maxStringLen), false
	}
	r.fail("unknown value type %d", t)
	return 0, "", false
}

// Read parses GGUF metadata from src.
func Read(src io.Reader) (Metadata, error) {
	r := &reader{r: bufio.NewReaderSize(src, 64<<10), left: maxHeaderBytes}
	var magic [4]byte
	r.read(magic[:])
	if r.err == nil && string(magic[:]) != "GGUF" {
		return Metadata{}, fmt.Errorf("%w: bad magic", ErrInvalid)
	}
	version := r.u32()
	if r.err == nil && version != 2 && version != 3 {
		return Metadata{}, fmt.Errorf("%w: version %d", ErrInvalid, version)
	}
	r.u64() // tensor count: unused
	kvCount := r.u64()
	if r.err == nil && kvCount > maxKV {
		return Metadata{}, fmt.Errorf("%w: too many metadata entries", ErrInvalid)
	}
	ints := map[string]int{}
	arrays := map[string][]int{}
	var arch string
	budget := maxKeptTotal
	for i := uint64(0); i < kvCount && r.err == nil; i++ {
		key := r.str(maxKeyLen)
		t := r.u32()
		if r.err != nil {
			break
		}
		if t == tArray {
			r.array(key, arch, arrays, &budget)
			continue
		}
		n, s, isInt := r.scalar(t)
		switch {
		case key == "general.architecture":
			arch = s
		case isInt && wanted(key):
			ints[key] = int(n)
		}
	}
	if r.err != nil {
		return Metadata{}, r.err
	}
	if arch == "" || strings.ContainsAny(arch, " \t\r\n") {
		return Metadata{}, fmt.Errorf("%w: no architecture", ErrInvalid)
	}
	return buildMetadata(arch, ints, arrays), nil
}

// buildMetadata assembles the architecture-prefixed values and drops implausible ones.
func buildMetadata(arch string, ints map[string]int, arrays map[string][]int) Metadata {
	md := Metadata{Architecture: arch}
	get := func(name string) int { return ints[arch+"."+name] }
	md.BlockCount, md.EmbeddingLength, md.ContextLength = get("block_count"), get("embedding_length"), get("context_length")
	md.HeadCount, md.HeadCountKV = get("attention.head_count"), get("attention.head_count_kv")
	md.KeyLength, md.ValueLength = get("attention.key_length"), get("attention.value_length")
	if a := arrays[arch+".attention.head_count"]; md.HeadCount == 0 {
		md.HeadCount = maxOf(a)
	}
	if a, present := arrays[arch+".attention.head_count_kv"]; present && a == nil {
		md.kvInvalid = true
	}
	if a := arrays[arch+".attention.head_count_kv"]; md.HeadCountKV == 0 && len(a) > 0 {
		md.HeadCountKV = maxOf(a)
		md.headCountKVLayers = a
	}
	md.sanitize()
	if p := get("pooling_type"); p >= 1 && p <= 4 {
		md.PoolingType = p
	}
	return md
}

// sanitize zeroes (= unknown) every implausible value so later arithmetic cannot overflow.
func (m *Metadata) sanitize() {
	in := func(v, hi int) int {
		if v < 1 || v > hi {
			return 0
		}
		return v
	}
	m.BlockCount = in(m.BlockCount, maxLayers)
	m.HeadCount = in(m.HeadCount, maxHeads)
	m.HeadCountKV = in(m.HeadCountKV, maxHeads)
	m.KeyLength = in(m.KeyLength, maxHeadDim)
	m.ValueLength = in(m.ValueLength, maxHeadDim)
	m.ContextLength = in(m.ContextLength, maxContext)
	m.EmbeddingLength = in(m.EmbeddingLength, maxEmbed)
	if m.HeadCount > 0 && m.HeadCountKV > m.HeadCount {
		m.HeadCountKV = 0
	}
	if m.HeadCountKV == 0 || len(m.headCountKVLayers) != m.BlockCount {
		m.headCountKVLayers = nil
	}
	for _, h := range m.headCountKVLayers {
		if h < 1 || h > maxHeads {
			m.headCountKVLayers = nil
			m.HeadCountKV = 0
			m.kvInvalid = true
			break
		}
	}
}

// array consumes one array value; only short, valid numeric arrays of the exact per-layer head-count keys
// are kept, within a global element budget.
func (r *reader) array(key, arch string, kept map[string][]int, budget *int) {
	et := r.u32()
	cnt := r.u64()
	if r.err != nil {
		return
	}
	if cnt > maxArrayLen {
		r.fail("array too long")
		return
	}
	switch {
	case et == tString:
		for j := uint64(0); j < cnt && r.err == nil; j++ {
			r.skipStr()
		}
	case fixedSize(et) > 0 && cnt <= maxKeptArray && int(cnt) <= *budget && arch != "" &&
		(key == arch+".attention.head_count" || key == arch+".attention.head_count_kv"):
		*budget -= int(cnt)
		vals := make([]int, 0, cnt)
		valid := true
		for j := uint64(0); j < cnt && r.err == nil; j++ {
			n, _, ok := r.scalar(et)
			valid = valid && ok
			vals = append(vals, int(n))
		}
		kept[key] = vals
		if !valid {
			kept[key] = nil // present but unusable
		}
	case fixedSize(et) > 0:
		r.skip(cnt * fixedSize(et))
	default:
		r.fail("unsupported array element type %d", et)
	}
}

// wanted reports whether a key holds one of the numeric attributes we keep.
func wanted(key string) bool {
	for _, s := range []string{".block_count", ".embedding_length", ".context_length", ".attention.head_count",
		".attention.head_count_kv", ".attention.key_length", ".attention.value_length", ".pooling_type"} {
		if strings.HasSuffix(key, s) {
			return true
		}
	}
	return false
}

func maxOf(a []int) int {
	m := 0
	for _, v := range a {
		m = max(m, v)
	}
	return m
}

// HeadDims returns the key and value head dimensions: the explicit attention.key_length/value_length,
// otherwise embedding_length / head_count. ok is false when neither is derivable.
func (m Metadata) HeadDims() (k, v int, ok bool) {
	derived := 0
	if m.HeadCount > 0 && m.EmbeddingLength > 0 {
		derived = m.EmbeddingLength / m.HeadCount
	}
	k, v = m.KeyLength, m.ValueLength
	if k == 0 {
		k = derived
	}
	if v == 0 {
		v = derived
	}
	return k, v, k > 0 && v > 0
}

// KVHeads returns the KV head count (head_count when head_count_kv is absent).
func (m Metadata) KVHeads() int {
	if m.HeadCountKV > 0 {
		return m.HeadCountKV
	}
	return m.HeadCount
}

// KVElementsPerToken is the number of KV cache elements one token occupies:
//
//	layers * kv_heads * (key_dim + value_dim)        (= 2 * layers * kv_heads * head_dim when k == v)
//
// With per-layer KV head arrays the per-layer counts are summed. Multiply by the bytes per element of the
// cache type (f16 = 2, q8_0 = 34/32, q4_0 = 18/32) for bytes per token. ok is false when the metadata is incomplete.
func (m Metadata) KVElementsPerToken() (elems int64, ok bool) {
	k, v, okDims := m.HeadDims()
	if !okDims || m.kvInvalid || m.BlockCount <= 0 || m.KVHeads() <= 0 {
		return 0, false
	}
	if k > maxHeadDim || v > maxHeadDim || m.BlockCount > maxLayers || m.KVHeads() > maxHeads {
		return 0, false
	}
	heads := int64(m.KVHeads()) * int64(m.BlockCount)
	if len(m.headCountKVLayers) == m.BlockCount {
		heads = 0
		for _, h := range m.headCountKVLayers {
			if h < 0 || h > maxHeads {
				return 0, false
			}
			heads += int64(h)
		}
	}
	hi, lo := bits.Mul64(uint64(heads), uint64(k+v))
	if heads <= 0 || hi != 0 || lo == 0 || lo > math.MaxInt64 {
		return 0, false
	}
	return int64(lo), true
}

// QuantizableKV reports whether block-quantized KV types (q8_0, q4_0: block size 32) can be used:
// both head dimensions must be multiples of 32, otherwise llama-server refuses to start.
func (m Metadata) QuantizableKV() bool {
	k, v, ok := m.HeadDims()
	return ok && k%32 == 0 && v%32 == 0
}
