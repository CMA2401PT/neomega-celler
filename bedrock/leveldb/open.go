// Package leveldb 以 Bedrock 压缩选项打开本机文件系统上的 LevelDB 数据库。
package leveldb

import (
	db "github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/opt"
)

// Open 复用引擎原生迭代器、快照与批量写入能力。读取既有数据库时由引擎按表头识别压缩格式；
// 新建表使用 raw deflate（opt.FlateCompression）。
func Open(directory string, readOnly bool) (*db.DB, error) {
	return db.OpenFile(directory, &opt.Options{
		ReadOnly:       readOnly,
		ErrorIfMissing: readOnly,
		Compression:    opt.FlateCompression,
		BlockSize:      16 * opt.KiB,
	})
}
