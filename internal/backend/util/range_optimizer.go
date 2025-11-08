package util

import (
	"context"
	"io"

	"github.com/restic/restic/internal/backend"
)

// RangeOptimizer optimizes HTTP range requests by rounding up small requests
// to a minimum size, reducing the number of API calls at the cost of slightly
// increased bandwidth usage.
type RangeOptimizer struct {
	MinRangeSize int
}

// Load implements optimized loading with minimum range size support.
// If the requested length is smaller than MinRangeSize, it fetches MinRangeSize
// bytes but only returns the requested amount to the caller.
func (opt *RangeOptimizer) Load(ctx context.Context, h backend.Handle, length int, offset int64,
	openReader func(ctx context.Context, h backend.Handle, length int, offset int64) (io.ReadCloser, error),
	fn func(rd io.Reader) error) error {

	// Determine actual fetch size (may be larger than requested to reduce API calls)
	fetchSize := length
	if opt.MinRangeSize > 0 && length > 0 && length < opt.MinRangeSize {
		// Round up small requests to minimum size to reduce API calls
		fetchSize = opt.MinRangeSize
	}

	// Fetch data (possibly more than requested)
	rd, err := openReader(ctx, h, fetchSize, offset)
	if err != nil {
		return err
	}

	// If we fetched more than requested, limit the reader to only return requested amount
	var reader io.Reader
	if fetchSize > length && length > 0 {
		reader = io.LimitReader(rd, int64(length))
	} else {
		reader = rd
	}

	// Execute the callback
	err = fn(reader)
	if err != nil {
		_ = rd.Close() // ignore secondary errors closing the reader
		return err
	}

	return rd.Close()
}
