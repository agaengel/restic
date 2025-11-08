package rest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/backend/layout"
)

// TestMinRangeSize verifies that small requests are rounded up to minRangeSize
// to reduce API calls (useful for S3-backed REST servers where API calls are expensive).
func TestMinRangeSize(t *testing.T) {
	testData := make([]byte, 2*1024*1024) // 2 MiB of test data
	for i := range testData {
		testData[i] = byte(i % 256)
	}

	var requestCount int
	var requestSizes []int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		rangeHeader := r.Header.Get("Range")

		var start, end int64
		if err := parseRangeForTest(rangeHeader, int64(len(testData)), &start, &end); err != nil {
			http.Error(w, err.Error(), http.StatusRequestedRangeNotSatisfiable)
			return
		}

		requestSizes = append(requestSizes, int(end-start+1))

		responseData := testData[start : end+1]
		w.Header().Set("Content-Type", ContentTypeV2)
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(responseData)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(responseData)
	}))
	defer server.Close()

	// Test with httpRangeMin = 256 KiB
	serverURL, _ := url.Parse(server.URL)
	be := &Backend{
		url:          serverURL,
		connections:  5,
		httpRangeMin: 256 * 1024, // 256 KiB minimum
		client:       http.Client{},
		Layout:       layout.NewRESTLayout(server.URL),
	}

	ctx := context.Background()
	handle := backend.Handle{
		Type: backend.PackFile,
		Name: "test",
	}

	// Request 64 KiB - should be rounded up to 256 KiB in the HTTP request
	requestSize := 64 * 1024
	reader, err := be.openReader(ctx, handle, requestSize, 0)
	if err != nil {
		t.Fatalf("Failed to open reader: %v", err)
	}
	defer reader.Close()

	// Read the requested amount
	result := make([]byte, requestSize)
	n, err := io.ReadFull(reader, result)
	if err != nil {
		t.Fatalf("Failed to read data: %v", err)
	}

	if n != requestSize {
		t.Errorf("Expected to read %d bytes, got %d", requestSize, n)
	}

	// Verify data is correct (only first 64 KiB)
	if !bytes.Equal(result, testData[:requestSize]) {
		t.Error("Data mismatch: read data does not match expected data")
	}

	// Should have made 1 request
	if requestCount != 1 {
		t.Errorf("Expected 1 request, got %d", requestCount)
	}

	// The HTTP request should have been for 256 KiB (rounded up)
	if len(requestSizes) != 1 || requestSizes[0] != 256*1024 {
		t.Errorf("Expected HTTP request size of %d bytes, got %v", 256*1024, requestSizes)
	}
}

// TestMinRangeSizeMultipleRequests tests that minRangeSize works with multiple reads
func TestMinRangeSizeMultipleRequests(t *testing.T) {
	testData := make([]byte, 1*1024*1024) // 1 MiB
	for i := range testData {
		testData[i] = byte(i % 256)
	}

	var requestCount int
	var totalBytesRequested int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		rangeHeader := r.Header.Get("Range")

		var start, end int64
		if err := parseRangeForTest(rangeHeader, int64(len(testData)), &start, &end); err != nil {
			http.Error(w, err.Error(), http.StatusRequestedRangeNotSatisfiable)
			return
		}

		totalBytesRequested += (end - start + 1)

		responseData := testData[start : end+1]
		w.Header().Set("Content-Type", ContentTypeV2)
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(responseData)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(responseData)
	}))
	defer server.Close()

	// Test with httpRangeMin = 128 KiB
	serverURL, _ := url.Parse(server.URL)
	be := &Backend{
		url:          serverURL,
		connections:  5,
		httpRangeMin: 128 * 1024, // 128 KiB minimum
		client:       http.Client{},
		Layout:       layout.NewRESTLayout(server.URL),
	}

	ctx := context.Background()
	handle := backend.Handle{
		Type: backend.PackFile,
		Name: "test",
	}

	// Make 5 small reads (32 KiB each)
	// Without httpRangeMin: 5 requests × 32 KiB = 160 KiB total
	// With httpRangeMin=128 KiB: 5 requests × 128 KiB = 640 KiB total (more bandwidth but fewer small requests)
	for i := 0; i < 5; i++ {
		offset := int64(i * 32 * 1024)
		reader, err := be.openReader(ctx, handle, 32*1024, offset)
		if err != nil {
			t.Fatalf("Failed to open reader for request %d: %v", i, err)
		}

		result := make([]byte, 32*1024)
		_, err = io.ReadFull(reader, result)
		reader.Close()

		if err != nil {
			t.Fatalf("Failed to read data for request %d: %v", i, err)
		}

		// Verify data
		expectedData := testData[offset : offset+32*1024]
		if !bytes.Equal(result, expectedData) {
			t.Errorf("Data mismatch for request %d", i)
		}
	}

	// Should have made 5 requests
	if requestCount != 5 {
		t.Errorf("Expected 5 requests, got %d", requestCount)
	}

	// Each request should have been rounded up to 128 KiB
	expectedTotal := int64(5 * 128 * 1024)
	if totalBytesRequested != expectedTotal {
		t.Errorf("Expected total of %d bytes requested, got %d", expectedTotal, totalBytesRequested)
	}

	t.Logf("Made %d requests totaling %d bytes (vs %d bytes without httpRangeMin)",
		requestCount, totalBytesRequested, 5*32*1024)
}

// parseRangeForTest parses HTTP Range headers for testing
func parseRangeForTest(rangeHeader string, fileSize int64, start, end *int64) error {
	if rangeHeader == "" {
		*start = 0
		*end = fileSize - 1
		return nil
	}

	// Parse "bytes=start-end" format
	var s, e int64
	n, err := fmt.Sscanf(rangeHeader, "bytes=%d-%d", &s, &e)
	if err != nil || n != 2 {
		return fmt.Errorf("invalid range header: %s", rangeHeader)
	}

	*start = s
	*end = e

	if *start < 0 || *end >= fileSize || *start > *end {
		return fmt.Errorf("invalid range: %d-%d (file size: %d)", *start, *end, fileSize)
	}

	return nil
}
