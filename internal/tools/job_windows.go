//go:build windows

package tools

import (
	"syscall"
	"unsafe"
)

// Windows Job Object 支持（里程碑 209）。
//
// 背景：`taskkill /T /F /PID` 需要枚举整机进程，在负载高/被安全软件挂钩的
// 环境里实测单次 **5.5~9 秒**（2026-12-01，455 进程的 Windows）。Bash 超时时
// 同步等它，既让"按 Ctrl+C 取消"迟迟不返回，又容易因超时预算不够而留下孤儿
// 孙进程（taskkill 被取消 → 主进程被 Kill → 孙进程被再孤儿化）。
//
// 改用 Job Object：进程一启动就放进一个 "KILL_ON_JOB_CLOSE" 的作业，
// 超时时 `TerminateJobObject` 由内核一次性终止整组，**不需要枚举进程**，
// 通常是毫秒级。`taskkill` 保留为兜底（Job 创建/分配失败的极少数情况）。
//
// 失败路径必须安全：任何一步失败都返回 nil，调用方回退 killTree。
type jobObject struct {
	h uintptr
}

var (
	kernel32Job = syscall.NewLazyDLL("kernel32.dll")

	procCreateJobObjectW         = kernel32Job.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32Job.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32Job.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32Job.NewProc("TerminateJobObject")
	procOpenProcessJob           = kernel32Job.NewProc("OpenProcess")
	procCloseHandleJob           = kernel32Job.NewProc("CloseHandle")
)

const (
	// JobObjectExtendedLimitInformation 的信息类编号。
	jobObjectExtendedLimitInformationClass = 9
	// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE：最后一个句柄关闭时终止组内全部进程。
	jobObjectLimitKillOnJobClose = 0x2000
	// AssignProcessToJobObject 要求 PROCESS_SET_QUOTA | PROCESS_TERMINATE。
	processSetQuota  = 0x0100
	processTerminate = 0x0001
)

// 以下结构体布局必须与 Windows SDK 一致（amd64 下 144 字节）。
// 字段名不影响布局，顺序/类型才影响；job_windows_test.go 里有 sizeof 断言。
type jobBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobIOCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobExtendedLimitInformation struct {
	BasicLimitInformation jobBasicLimitInformation
	IoInfo                jobIOCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// assignJob 把一个刚启动的进程放进"整组可终止"的 Job。
// 失败返回 nil（调用方回退 taskkill）。
func assignJob(pid int) *jobObject {
	if pid <= 0 {
		return nil
	}
	hJob, _, _ := procCreateJobObjectW.Call(0, 0)
	if hJob == 0 {
		return nil
	}
	info := jobExtendedLimitInformation{}
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	ok, _, _ := procSetInformationJobObject.Call(
		hJob, jobObjectExtendedLimitInformationClass,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if ok == 0 {
		closeJobHandle(hJob)
		return nil
	}
	hProc, _, _ := procOpenProcessJob.Call(processSetQuota|processTerminate, 0, uintptr(pid))
	if hProc == 0 {
		closeJobHandle(hJob)
		return nil
	}
	ok, _, _ = procAssignProcessToJobObject.Call(hJob, hProc)
	closeJobHandle(hProc)
	if ok == 0 {
		// 进程已在别的 Job 里且不允许嵌套（老系统）等：回退 taskkill。
		closeJobHandle(hJob)
		return nil
	}
	return &jobObject{h: hJob}
}

// Kill 终止 Job 内的全部进程（含已 fork 的孙进程）。幂等。
func (j *jobObject) Kill() {
	if j == nil || j.h == 0 {
		return
	}
	_, _, _ = procTerminateJobObject.Call(j.h, 1)
}

// Close 释放句柄。因为带 KILL_ON_JOB_CLOSE，进程还在时 Close 会一并终止它们
// （这正是兜底语义：Bash.Exec 收尾时不该还有活着的子进程）。
func (j *jobObject) Close() {
	if j == nil || j.h == 0 {
		return
	}
	closeJobHandle(j.h)
	j.h = 0
}

func closeJobHandle(h uintptr) {
	if h != 0 {
		_, _, _ = procCloseHandleJob.Call(h)
	}
}
