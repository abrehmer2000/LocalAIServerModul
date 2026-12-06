// Package management defines the small, versioned agent management protocol.
package management

// Plan actions and GPU modes carried in Plan.Action and Plan.GPU.
const (
	ActionDownload = "download"
	ActionStart    = "start"
	ActionStop     = "stop"
	GPUAuto        = "auto"
	GPUCPU         = "cpu"
)

// Model identifies one pinned model file.
type Model struct {
	ID         string `json:"id"`
	Repository string `json:"repository"`
	Filename   string `json:"filename"`
	Commit     string `json:"commit"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	// Embedding starts the engine in embeddings-only mode (llama-server --embeddings).
	Embedding bool `json:"embedding,omitempty"`
	// Hub marks a model from the open library (any Hugging Face GGUF the operator approved by hash); agents
	// have no catalog entry for it and trust the pinned descriptor of the control plane.
	Hub bool `json:"hub,omitempty"`
}

// Plan tells an agent what to do with which model.
type Plan struct {
	Generation string `json:"generation"`
	Action     string `json:"action"` // one of the Action* constants
	Model      Model  `json:"model"`
	GPU        string `json:"gpu"` // GPUAuto or GPUCPU
	// Optional operator overrides; 0 lets the agent choose from its hardware profile.
	Slots      int `json:"slots,omitempty"`
	CtxPerSlot int `json:"ctx_per_slot,omitempty"`
	// OnDemand keeps the verified model file but starts the engine only with the first request and stops it
	// again after IdleSeconds without requests (0 = DefaultIdleSeconds).
	OnDemand    bool `json:"on_demand,omitempty"`
	IdleSeconds int  `json:"idle_seconds,omitempty"`
}

// Bounds of Plan.IdleSeconds; DefaultIdleSeconds applies when it is 0.
const (
	DefaultIdleSeconds = 900
	MinIdleSeconds     = 5
	MaxIdleSeconds     = 86400
)

// Report is the node status snapshot sent to the central.
type Report struct {
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	CPUs       int    `json:"cpus"`
	GPU        string `json:"gpu,omitempty"`
	VRAMBytes  uint64 `json:"vram_bytes,omitempty"`
	FreeBytes  uint64 `json:"free_bytes,omitempty"`
	State      string `json:"state"`
	Generation string `json:"generation,omitempty"`
	Downloaded int64  `json:"downloaded,omitempty"`
	Total      int64  `json:"total,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Error      string `json:"error,omitempty"` // fixed error codes; never raw engine/download output

	// Effective engine profile, measured by the agent after the engine is ready.
	// Zero values mean "unknown"; the gateway then keeps its configured capacity.
	Slots         int    `json:"slots,omitempty"`          // parallel request slots of the running engine
	CtxPerSlot    int    `json:"ctx_per_slot,omitempty"`   // context tokens available to one slot
	Backend       string `json:"backend,omitempty"`        // one of engine.Backend* values
	AgentVersion  string `json:"agent_version,omitempty"`  // release version of the agent binary, e.g. "1.2.0"
	EngineVersion string `json:"engine_version,omitempty"` // short version token, e.g. "b7000" or "1.0.0"
	GPULayers     int    `json:"gpu_layers,omitempty"`     // model layers the engine put on the GPU (from its startup log)
	TotalLayers   int    `json:"total_layers,omitempty"`   // model layers in total; 0 = unknown
	RAMBytes      uint64 `json:"ram_bytes,omitempty"`      // total system memory, 0 = unknown
	Constrained   bool   `json:"constrained,omitempty"`    // memory is tight for this model; profile was reduced
	Instances     int    `json:"instances,omitempty"`      // engine processes behind this node (e.g. one per GPU)
	VisionNote    string `json:"vision_note,omitempty"`    // VisionNoteFailed: the pinned projector is missing; text only
	Vision        bool   `json:"vision,omitempty"`         // the engine runs with a multimodal projector (image input)
	UnloadAt      int64  `json:"unload_at,omitempty"`      // on-demand engine: planned unload time (Unix seconds), 0 = none

	// SlotGrants marks an agent that applies and acknowledges slot grants (further models on this machine).
	SlotGrants bool `json:"slot_grants,omitempty"`

	// NoHubModels: the operator switched off models of the open library on this agent. Older agents never set it and accept them.
	NoHubModels bool `json:"no_hub_models,omitempty"`

	// Ledger is the memory all model slots of this machine hold; only the machine's main node reports it.
	Ledger *Ledger `json:"ledger,omitempty"`

	// ReceivedAt is stamped by the central when the report arrives (Unix ms); it proves a heartbeat is fresh.
	ReceivedAt int64 `json:"received_at,omitempty"`

	// The operator-chosen local GGUF file, measured on the agent; the central pins it only after operator approval.
	LocalName    string `json:"local_name,omitempty"`    // base file name
	LocalSize    int64  `json:"local_size,omitempty"`    // bytes
	LocalSHA256  string `json:"local_sha256,omitempty"`  // empty while LocalChecked is still counting up
	LocalChecked int64  `json:"local_checked,omitempty"` // bytes hashed so far
	// LocalCopyVerified: the private copy is hash-verified, so the original is no longer needed (and is not opened again).
	LocalCopyVerified bool   `json:"local_copy_verified,omitempty"`
	LocalError        string `json:"local_error,omitempty"` // fixed code: local_model_unusable | local_model_invalid | local_model_unreadable
}

// Ledger is the memory split between the model slots of one machine, in bytes (0 = not available).
type Ledger struct {
	RAMUsed  uint64 `json:"ram_used"`
	RAMFree  uint64 `json:"ram_free"`
	VRAMUsed uint64 `json:"vram_used"`
	VRAMFree uint64 `json:"vram_free"`
}

// VisionNoteFailed is the Report.VisionNote value after a failed projector download.
const VisionNoteFailed = "mmproj_failed"

// Report.Error codes. They are fixed identifiers, never engine or download output, so the
// dashboard can map each one to an operator action (see the error catalog in the docs).
const (
	ErrDownloadFailed         = "download_failed"
	ErrDownloadStalled        = "download_stalled" // no progress for too long; the download is retried
	ErrDiskFull               = "disk_full"
	ErrHashMismatch           = "hash_mismatch"
	ErrEngineMissing          = "engine_missing"
	ErrEngineFailed           = "engine_failed"        // crashed repeatedly for an unrecognised reason
	ErrEngineTooOld           = "engine_too_old"       // llama-server rejected a launch flag
	ErrEngineOutOfMemory      = "engine_out_of_memory" // model or context did not fit into memory
	ErrModelLoadFailed        = "model_load_failed"    // llama-server could not load the model file
	ErrExternalEngineRunning  = "external_engine_running"
	ErrModelLoading           = "model_loading"            // request answer: the on-demand engine is not up yet
	ErrInsufficientMemorySlot = "insufficient_memory_slot" // another model slot of this server leaves too little memory
	ErrInvalidModel           = "invalid_model"
	ErrHubModelsDisabled      = "hub_models_disabled" // this agent does not accept models of the open library
	ErrModelNotDownloaded     = "model_not_downloaded"
	ErrLocalInvalid           = "local_model_invalid"     // Report.LocalError: the chosen file is not a usable GGUF
	ErrLocalUnreadable        = "local_model_unreadable"  // Report.LocalError: the chosen file cannot be read
	ErrLocalUnusable          = "local_model_unusable"    // Report.LocalError: missing, no regular .gguf file or no GGUF; reveals nothing more
	ErrLocalCopyNoSpace       = "local_copy_disk_full"    // Report.Error: no room to copy the chosen file into the private folder
	ErrLocalCopyStalled       = "local_copy_stalled"      // Report.Error: copying the chosen file made no progress for too long
	ErrLocalCopyFailed        = "local_copy_failed"       // Report.Error: reading the original or writing the copy failed
	ErrRuntimeUnsupported     = "runtime_unsupported"     // no official llama.cpp build for this platform/GPU
	ErrRuntimeDownloadFailed  = "runtime_download_failed" // runtime download or unpacking failed
	ErrRuntimeHashMismatch    = "runtime_hash_mismatch"   // downloaded runtime does not match the pinned SHA-256
)

// AffinityHeader carries the conversation affinity hash (never content) from the gateway to
// the node agent, which uses it to keep a conversation on the same engine instance.
const AffinityHeader = "X-KI-Affinity"

// KeepAliveHeader carries the seconds an Ollama client asked to keep an on-demand model loaded, from the gateway to
// our agents only. The gateway removes it from client requests, so only the gateway sets it.
const KeepAliveHeader = "X-KI-Keep-Alive"

// MaxKeepAliveSeconds caps what a client's keep_alive can extend the idle time to; "forever" (-1) means this.
const MaxKeepAliveSeconds = 3600

// LoadDeadlineHeader carries the seconds the gateway still waits for the answer; an agent never waits longer than
// that for an on-demand engine, so the gateway can still re-route. Set by the gateway only.
const LoadDeadlineHeader = "X-KI-Load-Deadline"

// LoadDeadlineMarginSeconds is what the agent leaves of the gateway's deadline for the re-route.
const LoadDeadlineMarginSeconds = 30

// KeepAliveUnload is the keep-alive value (header, tunnel.Task) for "unload an on-demand model after this request",
// Ollama's keep_alive 0. Fixed models ignore it.
const KeepAliveUnload = -1

// LoadPath is the agent endpoint that only loads (or, with KeepAliveUnload, unloads) the on-demand model; no inference.
const LoadPath = "/internal/load"
