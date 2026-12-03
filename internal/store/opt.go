package store

// Opt is a typed optional (F-04b 3.14): set or unset. An unset value is stored as NULL, so a
// writer cannot pass 0 for "not measured" (F-04b 3.3 point 2).
type Opt[T any] struct {
	v  T
	ok bool
}

// Some returns a set optional.
func Some[T any](v T) Opt[T] { return Opt[T]{v: v, ok: true} }

// None returns an unset optional.
func None[T any]() Opt[T] { return Opt[T]{} }

// Get returns the value and whether it is set.
func (o Opt[T]) Get() (T, bool) { return o.v, o.ok }

// Set reports whether the value is set.
func (o Opt[T]) Set() bool { return o.ok }

// Or returns the value, or def when unset (for display code only; never for a stored fact).
func (o Opt[T]) Or(def T) T {
	if o.ok {
		return o.v
	}
	return def
}

// Arg returns the value as a statement argument: nil for unset, else the value.
func (o Opt[T]) Arg() any {
	if !o.ok {
		return nil
	}
	return o.v
}
