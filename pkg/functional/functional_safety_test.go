package functional

import (
	"context"
	"errors"
	"testing"
)

func TestFunctional_NilCallbackAndOptionGuards(t *testing.T) {
	m := map[string]int{"a": 1}
	if got := FilterMap(m, nil); got != nil {
		t.Fatalf("expected nil from FilterMap with nil predicate, got %v", got)
	}
	if got := TransformMap[string, int, string](m, nil); got != nil {
		t.Fatalf("expected nil from TransformMap with nil fn, got %v", got)
	}

	errBoom := errors.New("boom")
	rErr := Err[int](errBoom)
	rOk := Ok(42)

	if got := rErr.UnwrapOrElse(nil); got != 0 {
		t.Fatalf("expected zero value on nil UnwrapOrElse, got %d", got)
	}
	if res := Map[int, string](rOk, nil); !res.IsErr() {
		t.Fatal("expected Err result from Map with nil callback")
	}
	if res := MapErr(rErr, nil); res.Err() != errBoom {
		t.Fatalf("expected original error from MapErr with nil callback, got %v", res.Err())
	}
	if res := AndThen[int, string](rOk, nil); !res.IsErr() {
		t.Fatal("expected Err result from AndThen with nil callback")
	}
	if res := OrElseGet(rErr, nil); res.Err() != errBoom {
		t.Fatalf("expected original error from OrElseGet with nil callback, got %v", res.Err())
	}
	if res := Apply[int, int](context.Background(), 1, nil, nil); !res.IsErr() {
		t.Fatal("expected Err result from Apply with nil fn")
	}
	if res := Apply(context.Background(), 5, func(v int) (int, error) { return v * 2, nil }, nil); !res.IsOk() || res.Unwrap() != 10 {
		t.Fatalf("expected Apply to ignore nil option and return 10, got %+v", res)
	}
	if res := ApplyOrElse(context.Background(), 1, func(int) (int, error) { return 0, errBoom }, nil); res.Err() != errBoom {
		t.Fatalf("expected original error from ApplyOrElse with nil fallback, got %v", res.Err())
	}
}
