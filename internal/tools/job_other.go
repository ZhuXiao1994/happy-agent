//go:build !windows

package tools

// jobObject 是非 Windows 平台的空实现：Unix 上子进程随父进程退出，
// 不需要整组终止（killTree 也会直接返回）。
type jobObject struct{}

func assignJob(pid int) *jobObject { return nil }

func (j *jobObject) Kill()  {}
func (j *jobObject) Close() {}
