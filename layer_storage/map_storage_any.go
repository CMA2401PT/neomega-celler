package layer_storage

import "maps"

// Map 以稀疏映射只保存非默认值位置，适合绝大多数位置为默认值的层。
type Map[T comparable] struct {
	DefaultValue T
	Data         map[uint16]T
}

func (Map[T]) Make() *Map[T] {
	return &Map[T]{}
}

func (s *Map[T]) IterNonDefault(fn func(Position, T) (next bool)) {
	if s.Data == nil {
		return
	}
	for i, v := range s.Data {
		if !fn(indexToPos(int(i)), v) {
			return
		}
	}
}

func (s *Map[T]) Get(pos Position) T {
	if value, ok := s.Data[uint16(posToIndex(pos))]; ok {
		return value
	}
	return s.DefaultValue
}

func (s *Map[T]) Default() T {
	return s.DefaultValue
}

func (s *Map[T]) InitWithDefault(data T) {
	s.DefaultValue = data
	s.Data = map[uint16]T{}
}

func (s *Map[T]) Set(pos Position, b T) {
	idx := uint16(posToIndex(pos))
	if b == s.DefaultValue {
		if s.Data != nil {
			delete(s.Data, idx)
		}
		return
	}
	if s.Data == nil {
		s.Data = map[uint16]T{}
	}
	s.Data[idx] = b
}

func (s *Map[T]) Same() (d T, allSame bool) {
	if len(s.Data) == 0 {
		return s.DefaultValue, true
	}
	// 未写入的位置仍隐含 DefaultValue，因此不满 4096 项时只要存在非默认值即非均匀层。
	if len(s.Data) < layerVolume {
		for _, v := range s.Data {
			if v != s.DefaultValue {
				return d, false
			}
		}
		return s.DefaultValue, true
	}
	var firstV T
	for _, v := range s.Data {
		firstV = v
		break
	}
	for _, v := range s.Data {
		if v != firstV {
			return d, false
		}
	}
	return firstV, true
}

func (s *Map[T]) CopyFrom(src Read[T]) {
	if placeHolderSrc, ok := src.(*PlaceHolder[T]); ok {
		s.InitWithDefault(placeHolderSrc.Default())
		return
	}
	if mapSrc, ok := src.(*Map[T]); ok {
		s.DefaultValue = mapSrc.Default()
		if mapSrc.Data == nil {
			s.Data = map[uint16]T{}
		} else {
			s.Data = maps.Clone(mapSrc.Data)
		}
		return
	}
	s.InitWithDefault(src.Default())
	for p, v := range src.IterNonDefault {
		s.Set(p, v)
	}
}

func MakeMapStorage[T comparable](defaultV T) *Map[T] {
	storage := &Map[T]{}
	storage.InitWithDefault(defaultV)
	return storage
}
