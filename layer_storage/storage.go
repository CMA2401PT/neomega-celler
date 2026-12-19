// Package layer_storage 以调色板、平铺数组、稀疏映射或均匀占位形式保存 16×16×16 个可比较值。
// 平铺下标采用 X-Z-Y 顺序：(x<<8)|(z<<4)|y，即 Y 变化最快。
package layer_storage

const (
	layerVolume = 4096
	wordBitSize = 32
)

// Position 表示一个 16³ 层内的局部坐标。
type Position struct{ X, Y, Z uint8 }

type integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64
}

// At 取坐标的低四位作为层内局部坐标，也适用于负数绝对坐标。
func At[X, Y, Z integer](x X, y Y, z Z) Position {
	return Position{X: uint8(x & 15), Y: uint8(y & 15), Z: uint8(z & 15)}
}

func posToIndex(pos Position) int {
	return (int(pos.X&0xf) << 8) | (int(pos.Z&0xf) << 4) | int(pos.Y&0xf)
}

func indexToPos(i int) Position {
	return Position{X: uint8(i >> 8 & 0xf), Y: uint8(i & 0xf), Z: uint8(i >> 4 & 0xf)}
}

type Read[T any] interface {
	Default() T
	IterNonDefault(func(Position, T) bool)
}
type Write[T any] interface {
	InitWithDefault(T)
	CopyFrom(Read[T])
}
type RandomRead[T any] interface {
	Read[T]
	Get(Position) T
}
type Storage[T any] interface {
	RandomRead[T]
	Write[T]
	Set(Position, T)
}
type StorageMaker[T any, S Storage[T]] interface{ Make() S }
