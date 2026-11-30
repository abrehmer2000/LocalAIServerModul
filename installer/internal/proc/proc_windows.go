package proc

import (
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// configureGroup hides the child's console window. Windows has no portable
// polite stop for console programs without a shared console, so Stop ends
// them forcibly; the core's SQLite data survives that (it commits atomically).
func configureGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

func askToStop(*exec.Cmd) bool { return false }

func killGroup(cmd *exec.Cmd) { _ = cmd.Process.Kill() }

// cleanUpGroup has nothing to do: ConfineChildren ends leftovers when the
// confining process exits.
func cleanUpGroup(*exec.Cmd) {}

// configureDetached starts the process without console and outside the
// caller's process group, so that closing the caller's console window does
// not end it.
func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

// ConfineChildren puts the calling process into a job object that ends all
// its descendants when the process ends, however it ends. Children inherit
// the job, so the engine never outlives the KI-Basis process that started it.
func ConfineChildren() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return err
	}
	// The handle stays open for the lifetime of the process on purpose:
	// closing it is what ends the descendants.
	return windows.AssignProcessToJobObject(job, windows.CurrentProcess())
}
