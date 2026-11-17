//go:build windows

package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// TestJobHelper is not a test. As "watchglass", it starts a child that
// would run for a minute (like an ffmpeg waiting on a silent camera),
// prints the child's pid and whether it is inside watchglass's job, then
// waits to be killed. As that child, it sleeps.
func TestJobHelper(t *testing.T) {
	switch os.Getenv("WATCHGLASS_JOB_HELPER") {
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "plain", "outside":
		mode := os.Getenv("WATCHGLASS_JOB_HELPER")
		os.Setenv("WATCHGLASS_JOB_HELPER", "sleep")
		var (
			p       *os.Process
			outside bool
			err     error
		)
		if mode == "outside" {
			p, outside, err = startOutsideJob(os.Args[0], "-test.run=^TestJobHelper$")
		} else {
			cmd := exec.Command(os.Args[0], "-test.run=^TestJobHelper$")
			err = cmd.Start()
			p = cmd.Process
		}
		if err != nil {
			fmt.Println("error", err)
			os.Exit(1)
		}
		fmt.Println(p.Pid, childJob != 0, inJob(p.Pid, childJob), outside)
		time.Sleep(time.Minute)
		os.Exit(0)
	default:
		t.Skip("helper process only")
	}
}

// inJob reports whether process pid is in job.
func inJob(pid int, job syscall.Handle) bool {
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION|syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var in int32
	r, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(h), uintptr(job), uintptr(unsafe.Pointer(&in)))
	return r != 0 && in != 0
}

// killed is what killedHelper saw: the child's pid, a handle to wait on
// it, whether it was in the helper's job, whether startOutsideJob said it
// started it outside, and the task's job (0 when not started as a task).
type killed struct {
	pid     int
	child   syscall.Handle
	in      bool
	outside bool
	taskJob syscall.Handle
}

// killedHelper runs the helper in mode and kills it the way taskkill /F
// does once its child is running. With inTask, the helper starts the way
// Task Scheduler starts a task: inside a job of the task's that lets no
// child leave, before any of its own code runs.
func killedHelper(t *testing.T, mode string, inTask bool) killed {
	t.Helper()
	helper := exec.Command(os.Args[0], "-test.run=^TestJobHelper$")
	helper.Env = append(os.Environ(), "WATCHGLASS_JOB_HELPER="+mode)
	out, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if inTask {
		helper.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createSuspended}
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	var k killed
	if inTask {
		k.taskJob = startInTaskJob(t, helper.Process)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	f := strings.Fields(line)
	if len(f) != 4 {
		helper.Process.Kill()
		t.Fatalf("helper said %q", line)
	}
	k.pid, _ = strconv.Atoi(f[0])
	k.child, err = syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION|syscall.SYNCHRONIZE|syscall.PROCESS_TERMINATE, false, uint32(k.pid))
	if err != nil {
		helper.Process.Kill()
		t.Fatalf("open child %d: %v", k.pid, err)
	}
	t.Cleanup(func() {
		syscall.TerminateProcess(k.child, 1)
		syscall.CloseHandle(k.child)
	})
	if f[1] != "true" {
		helper.Process.Kill()
		t.Skip("Windows refused the job here; watchglass runs without it, as before")
	}
	helper.Process.Kill() // TerminateProcess, as taskkill /F and Task Manager do
	helper.Wait()
	k.in, k.outside = f[2] == "true", f[3] == "true"
	return k
}

// An ffmpeg waiting on a camera that stopped answering ran on for good
// after watchglass was ended with taskkill /F, Task Manager or Task
// Scheduler's End, holding one of the camera's few stream slots. Every
// child is now in a job Windows closes when watchglass ends.
func TestChildEndsWhenWatchglassIsKilled(t *testing.T) {
	k := killedHelper(t, "plain", false)
	if !k.in {
		t.Errorf("child %d is not in watchglass's job", k.pid)
	}
	if ev, _ := syscall.WaitForSingleObject(k.child, 30_000); ev != syscall.WAIT_OBJECT_0 {
		t.Fatalf("child %d still running 30 s after watchglass was killed", k.pid)
	}
}

// The browser a double-click opens leaves the job, so it stays open when
// watchglass ends.
func TestBrowserOutlivesWatchglass(t *testing.T) {
	k := killedHelper(t, "outside", false)
	if !k.outside {
		t.Skip("the job this test runs in doesn't let a child leave it")
	}
	if k.in {
		t.Errorf("child %d started outside the job is in it", k.pid)
	}
	if ev, _ := syscall.WaitForSingleObject(k.child, 2_000); ev != uint32(syscall.WAIT_TIMEOUT) {
		t.Fatalf("child %d started outside the job ended with watchglass", k.pid)
	}
}

// createSuspended is CreateProcess's CREATE_SUSPENDED.
const createSuspended = 0x00000004

// startInTaskJob puts the suspended helper p in a job that lets no child
// leave, as a Task Scheduler task's job may, then lets it run. The job
// stays open, as the task's does while it runs, until the test ends.
func startInTaskJob(t *testing.T, p *os.Process) syscall.Handle {
	t.Helper()
	const access = syscall.PROCESS_TERMINATE | 0x0100 | 0x0800 // PROCESS_SET_QUOTA, PROCESS_SUSPEND_RESUME
	h, err := syscall.OpenProcess(access, false, uint32(p.Pid))
	if err != nil {
		p.Kill()
		t.Fatalf("open helper: %v", err)
	}
	defer syscall.CloseHandle(h)
	k32 := syscall.NewLazyDLL("kernel32.dll")
	job, _, err := k32.NewProc("CreateJobObjectW").Call(0, 0)
	if job == 0 {
		p.Kill()
		t.Fatalf("create the task's job: %v", err)
	}
	t.Cleanup(func() { syscall.CloseHandle(syscall.Handle(job)) })
	if ok, _, err := k32.NewProc("AssignProcessToJobObject").Call(job, uintptr(h)); ok == 0 {
		p.Kill()
		t.Skipf("Windows refused the task's job here: %v", err)
	}
	if st, _, _ := syscall.NewLazyDLL("ntdll.dll").NewProc("NtResumeProcess").Call(uintptr(h)); st != 0 {
		p.Kill()
		t.Fatalf("resume helper: status %#x", st)
	}
	return syscall.Handle(job)
}

// A ffmpeg left waiting on a silent camera ends with watchglass also when
// watchglass runs as a task, inside the task's job.
func TestChildEndsWhenWatchglassIsKilledInATask(t *testing.T) {
	k := killedHelper(t, "plain", true)
	if !k.in {
		t.Errorf("child %d is not in watchglass's job", k.pid)
	}
	if ev, _ := syscall.WaitForSingleObject(k.child, 30_000); ev != syscall.WAIT_OBJECT_0 {
		t.Fatalf("child %d still running 30 s after watchglass was killed", k.pid)
	}
}

// A task's job may let no child leave it. The browser a log-on task opens
// still leaves watchglass's job, which allows that, and stays in the
// task's, as it did before watchglass had a job: Windows lets a child
// break away from the inner jobs that allow it and keeps it in the first
// one that doesn't. So it stays open when watchglass is killed.
func TestBrowserOutlivesWatchglassInATask(t *testing.T) {
	k := killedHelper(t, "outside", true)
	if !k.outside {
		t.Errorf("starting the browser outside watchglass's job failed inside the task")
	}
	if k.in {
		t.Errorf("browser %d is in watchglass's job", k.pid)
	}
	if !inJob(k.pid, k.taskJob) {
		t.Errorf("browser %d left the task's job, which doesn't allow that", k.pid)
	}
	if ev, _ := syscall.WaitForSingleObject(k.child, 2_000); ev != uint32(syscall.WAIT_TIMEOUT) {
		t.Fatalf("browser %d ended with watchglass", k.pid)
	}
}
