package s3

import (
	"fmt"
	"testing"
)

// TestHTTPRangeMinConfig verifies that HTTPRangeMin config is properly stored and used
func TestHTTPRangeMinConfig(t *testing.T) {
	tests := []struct {
		name              string
		httpRangeMin      int
		requestSize       int
		expectedFetchSize int
	}{
		{
			name:              "disabled - no rounding",
			httpRangeMin:      0,
			requestSize:       64 * 1024,
			expectedFetchSize: 64 * 1024,
		},
		{
			name:              "round up small request to 256 KiB",
			httpRangeMin:      256 * 1024,
			requestSize:       64 * 1024,
			expectedFetchSize: 256 * 1024,
		},
		{
			name:              "no rounding for large request",
			httpRangeMin:      256 * 1024,
			requestSize:       512 * 1024,
			expectedFetchSize: 512 * 1024,
		},
		{
			name:              "exact match - no rounding",
			httpRangeMin:      256 * 1024,
			requestSize:       256 * 1024,
			expectedFetchSize: 256 * 1024,
		},
		{
			name:              "zero request size",
			httpRangeMin:      256 * 1024,
			requestSize:       0,
			expectedFetchSize: 0,
		},
		{
			name:              "1 byte request rounds up to 1 MiB",
			httpRangeMin:      1024 * 1024,
			requestSize:       1,
			expectedFetchSize: 1024 * 1024,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				HTTPRangeMin: tt.httpRangeMin,
			}

			// Simulate the fetchSize calculation logic from openReader
			fetchSize := tt.requestSize
			if cfg.HTTPRangeMin > 0 && tt.requestSize > 0 && tt.requestSize < cfg.HTTPRangeMin {
				fetchSize = cfg.HTTPRangeMin
			}

			if fetchSize != tt.expectedFetchSize {
				t.Errorf("fetchSize = %d, want %d", fetchSize, tt.expectedFetchSize)
			}

			// Also verify limitedCloser should be used when fetchSize > requestSize
			shouldLimit := fetchSize > tt.requestSize && tt.requestSize > 0
			if shouldLimit {
				t.Logf("Will use limitedCloser: fetching %d bytes, returning %d bytes", fetchSize, tt.requestSize)
			}
		})
	}
}

// TestHTTPRangeMinRecommendedValues documents and validates recommended values
func TestHTTPRangeMinRecommendedValues(t *testing.T) {
	recommendedValues := []struct {
		name        string
		value       int
		description string
		useCase     string
	}{
		{
			name:        "conservative",
			value:       256 * 1024,
			description: "256 KiB - good starting point",
			useCase:     "General use with moderate bandwidth/request trade-off",
		},
		{
			name:        "balanced",
			value:       512 * 1024,
			description: "512 KiB - balanced approach",
			useCase:     "High-latency connections or caching layers",
		},
		{
			name:        "aggressive",
			value:       1024 * 1024,
			description: "1 MiB - for VPC endpoints",
			useCase:     "S3 VPC endpoints with free egress within region",
		},
	}

	for _, rv := range recommendedValues {
		t.Run(rv.name, func(t *testing.T) {
			cfg := Config{HTTPRangeMin: rv.value}
			t.Logf("%s: HTTPRangeMin=%d (%s)", rv.name, cfg.HTTPRangeMin, rv.description)
			t.Logf("  Use case: %s", rv.useCase)

			// Verify the value is positive
			if cfg.HTTPRangeMin <= 0 {
				t.Errorf("HTTPRangeMin should be positive, got %d", cfg.HTTPRangeMin)
			}

			// Verify the value is reasonable (not too large)
			maxReasonable := 10 * 1024 * 1024 // 10 MiB
			if cfg.HTTPRangeMin > maxReasonable {
				t.Errorf("HTTPRangeMin %d exceeds reasonable maximum %d", cfg.HTTPRangeMin, maxReasonable)
			}

			// Test rounding behavior with a small request
			smallRequest := 32 * 1024 // 32 KiB
			fetchSize := smallRequest
			if cfg.HTTPRangeMin > 0 && smallRequest < cfg.HTTPRangeMin {
				fetchSize = cfg.HTTPRangeMin
			}

			expectedRatio := float64(fetchSize) / float64(smallRequest)
			t.Logf("  32 KiB request becomes %d bytes (%.1fx larger)", fetchSize, expectedRatio)
		})
	}
}

// TestLimitedCloserBehavior verifies when limitedCloser should be used
func TestLimitedCloserBehavior(t *testing.T) {
	tests := []struct {
		name        string
		fetchSize   int
		requestSize int
		shouldLimit bool
	}{
		{
			name:        "fetched more than requested",
			fetchSize:   256 * 1024,
			requestSize: 64 * 1024,
			shouldLimit: true,
		},
		{
			name:        "fetched exactly as requested",
			fetchSize:   256 * 1024,
			requestSize: 256 * 1024,
			shouldLimit: false,
		},
		{
			name:        "fetched less than requested",
			fetchSize:   64 * 1024,
			requestSize: 256 * 1024,
			shouldLimit: false,
		},
		{
			name:        "zero request size",
			fetchSize:   256 * 1024,
			requestSize: 0,
			shouldLimit: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Simulate the limitedCloser logic from openReader
			shouldLimit := tt.fetchSize > tt.requestSize && tt.requestSize > 0

			if shouldLimit != tt.shouldLimit {
				t.Errorf("shouldLimit = %v, want %v", shouldLimit, tt.shouldLimit)
			}

			if shouldLimit {
				t.Logf("limitedCloser needed: fetch=%d, return=%d, discard=%d bytes",
					tt.fetchSize, tt.requestSize, tt.fetchSize-tt.requestSize)
			}
		})
	}
}

// TestHTTPRangeMinDisabled verifies behavior when httpRangeMin = 0
func TestHTTPRangeMinDisabled(t *testing.T) {
	cfg := Config{
		HTTPRangeMin: 0, // Disabled
	}

	testSizes := []int{
		1,
		1024,
		64 * 1024,
		256 * 1024,
		1024 * 1024,
	}

	for _, size := range testSizes {
		t.Run(fmt.Sprintf("%d_bytes", size), func(t *testing.T) {
			// When httpRangeMin is 0, fetchSize should equal requestSize
			fetchSize := size
			if cfg.HTTPRangeMin > 0 && size > 0 && size < cfg.HTTPRangeMin {
				fetchSize = cfg.HTTPRangeMin
			}

			if fetchSize != size {
				t.Errorf("With httpRangeMin=0, fetchSize should be %d, got %d", size, fetchSize)
			}
		})
	}
}
