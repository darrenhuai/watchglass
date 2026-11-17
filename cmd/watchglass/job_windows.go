//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// Job object limits (winnt.h).
const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitBreakawayOK         = 0x00000800
	jobObjectLimitKillOnJobClose      = 0x00002000
)

// jobExtendedLimits is JOBOBJECT_EXTENDED_LIMIT_INFORMATION as laid out on
// 64-bit Windows, the only Windows builds released. On a 32-bit build the
// size is wrong, SetInformationJobObject refuses it, and watchglass runs
// without the job, as before.
type jobExtendedLimits struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
	IoInfo                  [6]uint64
	ProcessMemoryLimit      uintptr
	JobMemoryLimit          uintptr
	PeakProcessMemoryUsed   uintptr
	PeakJobMemoryUsed       uintptr
}

// killChildrenWithUs puts watchglass in a job object that Windows closes
// when watchglass ends, however it ends: Task Manager, taskkill /F and
// Task Scheduler's End button included. Closing the job ends every ffmpeg,
// tesseract or rapidocr watchglass started, so an ffmpeg still waiting on
// a camera that stopped answering doesn't outlive it and keep one of the
// camera's few stream slots. A process can be in more than one job since
// Windows 8, so this works under Task Scheduler and Windows Terminal too.
// The job lets a child leave it when asked (breakaway), which is how the
// browser a double-click opens stays open after watchglass ends. If any
// step fails, watchglass runs as it did before, without the job.
//
// It returns the job's handle, which stays open for the life of the
// process on purpose (0 when there is no job).
func killChildrenWithUs() syscall.Handle {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	create, set, assign := k32.NewProc("CreateJobObjectW"), k32.NewProc("SetInformationJobObject"), k32.NewProc("AssignProcessToJobObject")
	if create.Find() != nil || set.Find() != nil || assign.Find() != nil {
		return 0
	}
	h, _, _ := create.Call(0, 0)
	if h == 0 {
		return 0
	}
	job := syscall.Handle(h)
	info := jobExtendedLimits{LimitFlags: jobObjectLimitKillOnJobClose | jobObjectLimitBreakawayOK}
	if ok, _, _ := set.Call(h, jobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); ok == 0 {
		syscall.CloseHandle(job)
		return 0
	}
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		syscall.CloseHandle(job)
		return 0
	}
	if ok, _, _ := assign.Call(h, uintptr(self)); ok == 0 {
		syscall.CloseHandle(job)
		return 0
	}
	return job
}

// childJob is the job every child of watchglass joins (0 if none). Set
// before main runs, so the first ffmpeg is already in it.
var childJob = killChildrenWithUs()

// createBreakawayFromJob is CreateProcess's CREATE_BREAKAWAY_FROM_JOB.
const createBreakawayFromJob = 0x01000000

// startOutsideJob starts a program that should outlive watchglass outside
// its job: the browser a double-click opens would otherwise close when
// watchglass does, if it wasn't running already. A job watchglass was
// started in (a Task Scheduler task's, say) may not let a child leave it.
// Windows then still takes the program out of watchglass's job, which
// allows it, and leaves it in the task's, where it was before watchglass
// had a job of its own. If the start fails anyway, the program starts as
// any child does, inside the jobs. outside says whether it left
// watchglass's job.
func startOutsideJob(name string, args ...string) (p *os.Process, outside bool, err error) {
	if childJob != 0 {
		cmd := exec.Command(name, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createBreakawayFromJob}
		if cmd.Start() == nil {
			return cmd.Process, true, nil
		}
	}
	cmd := exec.Command(name, args...)
	err = cmd.Start()
	return cmd.Process, childJob == 0, err
}
