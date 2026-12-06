package management

// Engine sizing limits shared by the engine command line builder, the agent and the control plane.
const (
	MaxSlots      = 64
	MinCtxPerSlot = 512
	// MinReportedCtxPerSlot is the smallest measured context a report may carry: tiny models train on 256.
	MinReportedCtxPerSlot = 128
	MaxCtxPerSlot         = 131072
)

// Report.State values.
const (
	StateIdle        = "idle"
	StateExternal    = "external"
	StateDownloading = "downloading"
	StateVerifying   = "verifying"
	StateCopying     = "copying" // the operator's own GGUF is being copied into the private model folder
	StateDownloaded  = "downloaded"
	StateStarting    = "starting"
	StateRunning     = "running"
	StateStopped     = "stopped"
	StateError       = "error"
	// StateStandby means the model is ready on disk and its engine starts with the next request (on-demand plan).
	StateStandby = "standby"
	// StateRuntimeDownloading means the agent fetches and verifies its llama.cpp runtime.
	StateRuntimeDownloading = "runtime_downloading"
)

// Report.Backend values.
const (
	BackendCPU    = "cpu"
	BackendCUDA   = "cuda"
	BackendROCm   = "rocm"
	BackendVulkan = "vulkan"
	BackendMetal  = "metal"
)

var validStates = map[string]bool{StateIdle: true, StateExternal: true, StateDownloading: true, StateVerifying: true, StateCopying: true,
	StateDownloaded: true, StateStarting: true, StateRunning: true, StateStopped: true, StateError: true,
	StateRuntimeDownloading: true, StateStandby: true}

var validErrors = map[string]bool{ErrDownloadFailed: true, ErrDownloadStalled: true, ErrDiskFull: true,
	ErrLocalCopyNoSpace: true, ErrLocalCopyStalled: true, ErrLocalCopyFailed: true, ErrHashMismatch: true,
	ErrEngineMissing: true, ErrEngineFailed: true, ErrEngineTooOld: true, ErrEngineOutOfMemory: true, ErrModelLoadFailed: true,
	ErrExternalEngineRunning: true, ErrInvalidModel: true, ErrHubModelsDisabled: true, ErrModelNotDownloaded: true,
	ErrRuntimeUnsupported: true, ErrRuntimeDownloadFailed: true, ErrRuntimeHashMismatch: true}

var validBackends = map[string]bool{BackendCPU: true, BackendCUDA: true, BackendROCm: true, BackendVulkan: true, BackendMetal: true}

// ValidState reports whether s is a known report state; the empty state is accepted (not reported yet).
func ValidState(s string) bool { return s == "" || validStates[s] }

// ValidError reports whether code is a known report error code; "" means no error.
func ValidError(code string) bool { return code == "" || validErrors[code] }

// ValidBackend reports whether b is a known backend; "" means unknown.
func ValidBackend(b string) bool { return b == "" || validBackends[b] }
