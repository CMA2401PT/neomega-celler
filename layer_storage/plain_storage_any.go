package layer_storage

// Plain 以长度 4096 的平铺数组保存一个层的值，下标采用 X-Z-Y 顺序。
type Plain[T comparable] struct {
	DefaultValue T
	Data         []T
}

func (Plain[T]) Make() *Plain[T] {
	return &Plain[T]{}
}

func (s *Plain[T]) Get(pos Position) T {
	return s.Data[posToIndex(pos)]
}

func (s *Plain[T]) IterNonDefault(fn func(Position, T) (next bool)) {
	if s.Data == nil {
		return
	}
	for i, v := range s.Data {
		if v == s.DefaultValue {
			continue
		}
		if !fn(indexToPos(i), v) {
			return
		}
	}
}

func (s *Plain[T]) Default() T {
	return s.DefaultValue
}

func (s *Plain[T]) InitWithDefault(data T) {
	s.DefaultValue = data
	if s.Data == nil {
		s.Data = make([]T, layerVolume)
	}
	for i := 0; i < layerVolume; i++ {
		s.Data[i] = data
	}
}

func (s *Plain[T]) Set(pos Position, b T) {
	s.Data[posToIndex(pos)] = b
}

func (s *Plain[T]) Same() (d T, allSame bool) {
	first := s.Data[0]
	for i := 1; i < layerVolume; i++ {
		if first != s.Data[i] {
			return d, false
		}
	}
	return first, true
}

func (s *Plain[T]) CopyFrom(src Read[T]) {
	if placeHolderSrc, ok := src.(*PlaceHolder[T]); ok {
		s.InitWithDefault(placeHolderSrc.Default())
		return
	}
	if plainSrc, ok := src.(*Plain[T]); ok {
		s.DefaultValue = plainSrc.Default()
		if s.Data == nil {
			s.Data = make([]T, layerVolume)
		}
		copy(s.Data, plainSrc.Data)
		return
	}
	s.InitWithDefault(src.Default())
	for p, v := range src.IterNonDefault {
		s.Data[posToIndex(p)] = v
	}
}

func MakePlainStorage[T comparable](defaultV T) *Plain[T] {
	storage := &Plain[T]{}
	storage.InitWithDefault(defaultV)
	return storage
}
