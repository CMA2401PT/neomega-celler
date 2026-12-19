// Package storage 为原生存档文件提供文件后端抽象。每个后端及其句柄归单个调用方使用；
// 并发计算应在后端之外完成。
package storage

import (
	"io"
	"io/fs"
	"os"
)

// File 支持按扇区随机读写。Close 释放句柄；修改何时持久化由所属后端的 Commit 决定。
type File interface {
	fs.File
	io.ReaderAt
	io.WriterAt
	io.Writer
	Truncate(int64) error
}

// Writer 在 fs.FS 基础上扩展世界与 region 文件所需的写操作。
// 只读调用方可直接传入普通 fs.FS。
type Writer interface {
	fs.FS
	OpenFile(name string, flag int) (File, error)
	MkdirAll(name string) error
	Remove(name string) error
	Rename(oldName, newName string) error
	Commit() error
}

// WriteFile 将数据写入单个文件；持久化时机由后端的 Commit 控制。
func WriteFile(dst Writer, name string, data []byte) error {
	f, err := dst.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	n, err := f.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
