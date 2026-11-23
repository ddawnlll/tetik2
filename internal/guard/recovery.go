package guard

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// RecoveryAccount is comparable account evidence read before and after history.
type RecoveryAccount struct{ Wallet, Position, UpdatedMS int64 }

// Income identifies one exchange income transaction, in micro-USDT.
type Income struct {
	Kind       string
	ID, Amount int64
}

// Fill identifies one exchange fill, in signed lots.
type Fill struct{ ID, Lots int64 }

// History is the complete exchange history over the requested inclusive interval.
type History struct {
	Income []Income
	Fills  []Fill
}

// RecoverySource supplies independently rereadable, complete exchange evidence.
type RecoverySource interface {
	Account(context.Context) (RecoveryAccount, error)
	History(context.Context, time.Time, time.Time) (History, error)
}

func normalized(h History) History {
	h.Income = slices.Clone(h.Income)
	h.Fills = slices.Clone(h.Fills)
	slices.SortFunc(h.Income, func(a, b Income) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	slices.SortFunc(h.Fills, func(a, b Fill) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return h
}

// Reconstruct reverses verified income only when the midnight position was flat.
func Reconstruct(ctx context.Context, src RecoverySource, now func() time.Time) (int64, error) {
	for attempt := 0; attempt < 3; attempt++ {
		cutoff := now()
		midnight := time.Date(cutoff.UTC().Year(), cutoff.UTC().Month(), cutoff.UTC().Day(), 0, 0, 0, 0, time.UTC)
		first, err := src.History(ctx, midnight, cutoff)
		if err != nil {
			return 0, err
		}
		first = normalized(first)
		a, err := src.Account(ctx)
		if err != nil {
			return 0, err
		}
		next := now()
		if utcDay(next) != utcDay(cutoff) || next.Before(cutoff) {
			return 0, errors.New("clock moved during recovery")
		}
		second, err := src.History(ctx, midnight, next)
		if err != nil {
			return 0, err
		}
		second = normalized(second)
		b, err := src.Account(ctx)
		if err != nil {
			return 0, err
		}
		end := now()
		if utcDay(end) != utcDay(cutoff) || end.Before(next) {
			return 0, errors.New("clock moved during recovery")
		}
		if a != b || a.UpdatedMS > cutoff.UnixMilli() || !slices.Equal(first.Income, second.Income) || !slices.Equal(first.Fills, second.Fills) {
			if attempt < 2 {
				timer := time.NewTimer(10 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return 0, ctx.Err()
				case <-timer.C:
				}
			}
			continue
		}
		var lots, income int64
		for i, f := range first.Fills {
			if i > 0 && first.Fills[i-1].ID == f.ID {
				return 0, errors.New("duplicate recovery fill")
			}
			n, ok := equity(Balance{Wallet: lots, Unrealized: f.Lots})
			if !ok {
				return 0, errors.New("fill sum overflow")
			}
			lots = n
		}
		if lots != a.Position {
			return 0, errors.New("midnight position was not flat")
		}
		for i, x := range first.Income {
			if i > 0 && first.Income[i-1].Kind == x.Kind && first.Income[i-1].ID == x.ID {
				return 0, errors.New("duplicate recovery income")
			}
			n, ok := equity(Balance{Wallet: income, Unrealized: x.Amount})
			if !ok {
				return 0, errors.New("income sum overflow")
			}
			income = n
		}
		opening := a.Wallet - income
		if opening <= 0 || income < 0 && opening < a.Wallet || income > 0 && opening > a.Wallet {
			return 0, errors.New("invalid opening balance")
		}
		return opening, nil
	}
	return 0, errors.New("recovery evidence remained inconsistent")
}
