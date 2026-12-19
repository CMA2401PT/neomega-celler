package bedrock

import (
	"errors"
	"fmt"
	"io/fs"

	"celler"
	"github.com/df-mc/goleveldb/leveldb"
	nbt "neomega-nbt/presets/v1"
)

const (
	digpPrefix  = "digp"
	actorPrefix = "actorprefix"
	actorIDSize = 8
)

// Actor 表示一条待写入的 Bedrock 实体记录；ID 为 digp 索引中的 8 字节实体键。
type Actor struct {
	ID  [actorIDSize]byte
	NBT nbt.Document
}

// ReadChunkActors 读取指定区块柱子的实体列表。
// Bedrock 通过 digp 记录保存每柱的实体 ID 列表，每个 ID 对应一条 actorprefix 记录；
// 缺失或单条损坏的实体记录会被跳过，不影响同一柱子其余实体的读取。
func (w *World) ReadChunkActors(dimension int32, pos celler.ChunkPos) ([]nbt.Document, error) {
	if w.closed {
		return nil, fs.ErrClosed
	}
	key := append([]byte(digpPrefix), ChunkPrefix(pos, dimension)...)
	data, err := w.DB.Get(key, nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data)%actorIDSize != 0 {
		return nil, fmt.Errorf("digp record length %d is not a multiple of %d", len(data), actorIDSize)
	}
	documents := make([]nbt.Document, 0, len(data)/actorIDSize)
	for offset := 0; offset < len(data); offset += actorIDSize {
		actorKey := append([]byte(actorPrefix), data[offset:offset+actorIDSize]...)
		value, err := w.DB.Get(actorKey, nil)
		if errors.Is(err, leveldb.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		document, err := nbt.DecodeDocument(value, nbt.EncodingLittleEndian)
		if err != nil {
			// 单条实体损坏不应让整柱读取失败。
			continue
		}
		documents = append(documents, document)
	}
	return documents, nil
}

// WriteChunkActors 在单个 LevelDB batch 中原子写入指定区块柱子的 digp 索引及每条 actorprefix 记录。
// actors 为空时删除该柱的 digp 记录。
func (w *World) WriteChunkActors(dimension int32, pos celler.ChunkPos, actors []Actor) error {
	if w.closed {
		return fs.ErrClosed
	}
	if w.readOnly {
		return fs.ErrPermission
	}
	batch := new(leveldb.Batch)
	if err := appendActorBatch(batch, ChunkPrefix(pos, dimension), actors); err != nil {
		return err
	}
	return w.DB.Write(batch, nil)
}

func appendActorBatch(batch *leveldb.Batch, chunkPrefix []byte, actors []Actor) error {
	ids := make([]byte, 0, len(actors)*actorIDSize)
	for _, actor := range actors {
		data, err := nbt.EncodeDocument(actor.NBT, nbt.EncodingLittleEndian)
		if err != nil {
			return err
		}
		key := append([]byte(actorPrefix), actor.ID[:]...)
		batch.Put(key, data)
		ids = append(ids, actor.ID[:]...)
	}
	digpKey := append([]byte(digpPrefix), chunkPrefix...)
	if len(ids) == 0 {
		batch.Delete(digpKey)
	} else {
		batch.Put(digpKey, ids)
	}
	return nil
}
