package storage

import packfs "neomega-packfs"

// Pack 包装借用的 PackFS 容器。调用方负责 Close、Snapshot 与 Restore。
// 容器及其全部句柄须在同一个 goroutine 中使用。
type Pack struct{ *packfs.PackFS }

func (p Pack) OpenFile(name string, flag int) (File, error) {
	return p.PackFS.OpenFile(name, flag)
}

var _ Writer = Pack{}
var _ Writer = (*Directory)(nil)
