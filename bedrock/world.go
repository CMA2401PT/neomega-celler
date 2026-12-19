// Package bedrock 负责 Bedrock 原生存档的读取、编辑与写入，涵盖 LevelDB 区块记录、
// 多层 persistent/runtime/network subchunk、生物群系、实体（digp/actorprefix）及 level.dat。
package bedrock

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"celler"
	native "celler/bedrock/leveldb"
	"celler/storage"
	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/opt"
	"github.com/df-mc/goleveldb/leveldb/util"
	nbt "neomega-nbt/presets/v1"
)

const levelHeaderSize = 8

// Options 控制打开 Bedrock 世界目录的模式。
type Options struct{ ReadOnly bool }

// World 拥有本机 LevelDB 引擎实例。DB 暴露原生 batch、快照与非区块记录；
// Files 指向包含 level.dat 及辅助文件的世界目录视图。
type World struct {
	DB        *leveldb.DB
	Files     fs.FS
	directory *storage.Directory
	readOnly  bool
	closed    bool
}

func Open(directory string, options Options) (*World, error) {
	w := &World{readOnly: options.ReadOnly}
	if options.ReadOnly {
		w.Files = os.DirFS(directory)
	} else {
		var err error
		w.directory, err = storage.OpenDirectory(directory)
		if err != nil {
			return nil, err
		}
		w.Files = w.directory
	}
	db, err := native.Open(filepath.Join(directory, "db"), options.ReadOnly)
	if err != nil {
		return nil, err
	}
	w.DB = db
	return w, nil
}

// NewReadOnly 用已经打开的数据库和世界文件组成只读世界。
// mcworld 的 LevelDB 不在目录里，调用方负责在 Close 之后释放自己的文件。
func NewReadOnly(db *leveldb.DB, files fs.FS) *World {
	return &World{DB: db, Files: files, readOnly: true}
}

func (w *World) ReadChunk(dimension int32, pos celler.ChunkPos) (*Chunk, error) {
	if w.closed {
		return nil, fs.ErrClosed
	}
	c := NewChunk(pos, dimension)
	iter := w.DB.NewIterator(util.BytesPrefix(ChunkPrefix(pos, dimension)), nil)
	defer iter.Release()
	for iter.Next() {
		p, d, suffix, ok := ParseChunkKey(iter.Key())
		if ok && p == pos && d == dimension {
			c.Records[suffix] = bytes.Clone(iter.Value())
		}
	}
	if err := iter.Error(); err != nil {
		return nil, err
	}
	if len(c.Records) == 0 {
		return nil, fs.ErrNotExist
	}
	return c, nil
}

// WriteChunk 在单个 LevelDB batch 中原子替换该区块已识别的记录集合，
// 其他数据库键保持不变。WriteOptions.Sync 控制单批持久化策略。
func (w *World) WriteChunk(c *Chunk, options *opt.WriteOptions) error {
	if w.closed {
		return fs.ErrClosed
	}
	if w.readOnly {
		return fs.ErrPermission
	}
	prefix := ChunkPrefix(c.Pos, c.Dimension)
	batch := new(leveldb.Batch)
	for suffix, value := range c.Records {
		key, err := chunkRecordKey(prefix, c.Pos, c.Dimension, suffix)
		if err != nil {
			return err
		}
		batch.Put(key, value)
	}
	iter := w.DB.NewIterator(util.BytesPrefix(prefix), nil)
	for iter.Next() {
		p, d, suffix, ok := ParseChunkKey(iter.Key())
		if ok && p == c.Pos && d == c.Dimension {
			if _, keep := c.Records[suffix]; !keep {
				batch.Delete(iter.Key())
			}
		}
	}
	err := iter.Error()
	iter.Release()
	if err != nil {
		return err
	}
	return w.DB.Write(batch, options)
}
func (w *World) DeleteChunk(dimension int32, pos celler.ChunkPos, options *opt.WriteOptions) error {
	return w.WriteChunk(NewChunk(pos, dimension), options)
}

// ScanChunks reads a consistent database snapshot. It buffers one X/Z group's
// dimensions, cloning record bytes before the underlying iterator advances.
func (w *World) ScanChunks(fn func(*Chunk) error) error {
	if w.closed {
		return fs.ErrClosed
	}
	snapshot, err := w.DB.GetSnapshot()
	if err != nil {
		return err
	}
	defer snapshot.Release()
	iter := snapshot.NewIterator(nil, nil)
	defer iter.Release()
	var current celler.ChunkPos
	have := false
	group := map[int32]*Chunk{}
	flush := func() error {
		dims := make([]int32, 0, len(group))
		for d := range group {
			dims = append(dims, d)
		}
		sort.Slice(dims, func(i, j int) bool { return dims[i] < dims[j] })
		for _, d := range dims {
			if err := fn(group[d]); err != nil {
				return err
			}
		}
		clear(group)
		return nil
	}
	for iter.Next() {
		pos, dim, suffix, ok := ParseChunkKey(iter.Key())
		if !ok {
			continue
		}
		if have && pos != current {
			if err := flush(); err != nil {
				return err
			}
		}
		current = pos
		have = true
		c := group[dim]
		if c == nil {
			c = NewChunk(pos, dim)
			group[dim] = c
		}
		c.Records[suffix] = bytes.Clone(iter.Value())
	}
	if err := iter.Error(); err != nil {
		return err
	}
	return flush()
}

// Level retains the Bedrock level.dat header version and little-endian root.
type Level struct {
	Version uint32
	NBT     nbt.Document
}

func (w *World) ReadLevel() (Level, error) {
	if w.closed {
		return Level{}, fs.ErrClosed
	}
	data, err := fs.ReadFile(w.Files, "level.dat")
	if err != nil {
		return Level{}, err
	}
	if len(data) < levelHeaderSize || uint64(binary.LittleEndian.Uint32(data[4:])) != uint64(len(data)-levelHeaderSize) {
		return Level{}, fmt.Errorf("invalid level.dat length")
	}
	doc, err := nbt.DecodeDocument(data[levelHeaderSize:], nbt.EncodingLittleEndian)
	return Level{Version: binary.LittleEndian.Uint32(data), NBT: doc}, err
}
func (w *World) WriteLevel(level Level) error {
	if w.closed {
		return fs.ErrClosed
	}
	if w.readOnly {
		return fs.ErrPermission
	}
	data, err := nbt.EncodeDocument(level.NBT, nbt.EncodingLittleEndian)
	if err != nil {
		return err
	}
	header := binary.LittleEndian.AppendUint32(nil, level.Version)
	header = binary.LittleEndian.AppendUint32(header, uint32(len(data)))
	if err = storage.WriteFile(w.directory, "level.dat.tmp", append(header, data...)); err != nil {
		return err
	}
	if err = w.directory.Rename("level.dat.tmp", "level.dat"); err != nil {
		return err
	}
	return w.directory.Commit()
}
func (w *World) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	err := w.DB.Close()
	if w.directory != nil {
		err = errors.Join(err, w.directory.Commit())
	}
	return err
}
