package marketdata

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxListingPages = 200

type datasetKind string

const (
	kindKlines  datasetKind = "klines"
	kindFunding datasetKind = "funding"
)

func (k datasetKind) key(symbol, interval string, value month) string {
	var stem string
	if k == kindFunding {
		stem = symbol + "-fundingRate-" + value.String()
	} else {
		stem = symbol + "-" + interval + "-" + value.String()
	}
	return k.listPrefix(symbol, interval) + stem + ".zip"
}

func (k datasetKind) listPrefix(symbol, interval string) string {
	if k == kindFunding {
		return "data/futures/um/monthly/fundingRate/" + symbol + "/"
	}
	return "data/futures/um/monthly/klines/" + symbol + "/" + interval + "/"
}

type datasetArchive struct {
	bytes       []byte
	checksumHex string
}

type bucketAPI interface {
	symbols(ctx context.Context) ([]string, error)
	months(ctx context.Context, kind datasetKind, symbol, interval string) ([]month, error)
	archive(ctx context.Context, kind datasetKind, symbol, interval string, value month) (datasetArchive, error)
}

type httpBucket struct {
	base   string
	client *http.Client
	policy retryPolicy
}

func newHTTPBucket(cfg *datasetConfig) *httpBucket {
	return &httpBucket{
		base:   strings.TrimSuffix(cfg.baseURL, "/"),
		client: &http.Client{Timeout: time.Duration(cfg.requestTimeoutMS) * time.Millisecond},
		policy: cfg.retryPolicy(),
	}
}

func (b *httpBucket) get(ctx context.Context, path string) ([]byte, error) {
	var body []byte
	err := retryDo(ctx, b.policy, func() error {
		value, err := b.getOnce(ctx, b.base+"/"+path)
		if err == nil {
			body = value
		}
		return err
	})
	return body, err
}

func (b *httpBucket) getOnce(ctx context.Context, target string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("network: %w", err)
	}
	request.Header.Set("User-Agent", "tetik-dataset/0.1")
	response, err := b.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("network: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusServiceUnavailable {
		return nil, &rateLimitedError{retryAfterMS: bucketRetryAfter(response.Header)}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 200))
		return nil, &httpStatusError{status: response.StatusCode, body: string(body)}
	}
	return io.ReadAll(response.Body)
}

func bucketRetryAfter(header http.Header) int64 {
	text := strings.TrimSpace(header.Get("Retry-After"))
	if seconds, err := strconv.ParseUint(text, 10, 64); err == nil {
		return int64(seconds) * 1000
	}
	return 5000
}

func (b *httpBucket) listingPage(ctx context.Context, prefix, marker string) (listing, error) {
	values := url.Values{}
	values.Set("delimiter", "/")
	values.Set("prefix", prefix)
	values.Set("max-keys", "1000")
	if marker != "" {
		values.Set("marker", marker)
	}
	var page listing
	err := retryDo(ctx, b.policy, func() error {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, b.base+"?"+values.Encode(), nil)
		if err != nil {
			return fmt.Errorf("network: %w", err)
		}
		request.Header.Set("User-Agent", "tetik-dataset/0.1")
		response, err := b.client.Do(request)
		if err != nil {
			return fmt.Errorf("network: %w", err)
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return &httpStatusError{status: response.StatusCode, body: "listing " + prefix}
		}
		body, err := io.ReadAll(response.Body)
		if err != nil {
			return fmt.Errorf("network: %w", err)
		}
		page, err = parseListing(string(body))
		return err
	})
	return page, err
}

func (b *httpBucket) listAll(ctx context.Context, prefix string) (listing, error) {
	var all listing
	marker := ""
	for page := 0; page < maxListingPages; page++ {
		current, err := b.listingPage(ctx, prefix, marker)
		if err != nil {
			return listing{}, err
		}
		all.prefixes = append(all.prefixes, current.prefixes...)
		all.keys = append(all.keys, current.keys...)
		if !current.truncated {
			return all, nil
		}
		marker = current.nextMarker
		if marker == "" && len(current.prefixes) > 0 {
			marker = current.prefixes[len(current.prefixes)-1]
		}
		if marker == "" && len(current.keys) > 0 {
			marker = current.keys[len(current.keys)-1].key
		}
		if marker == "" {
			return listing{}, fmt.Errorf("decode: listing %s is truncated without a marker", prefix)
		}
	}
	return listing{}, fmt.Errorf("decode: listing %s did not finish in %d pages", prefix, maxListingPages)
}

func (b *httpBucket) symbols(ctx context.Context) ([]string, error) {
	all, err := b.listAll(ctx, "data/futures/um/monthly/klines/")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var symbols []string
	for _, prefix := range all.prefixes {
		if symbol, ok := symbolFromPrefix(prefix); ok && !seen[symbol] {
			seen[symbol] = true
			symbols = append(symbols, symbol)
		}
	}
	sort.Strings(symbols)
	return symbols, nil
}

func (b *httpBucket) months(ctx context.Context, kind datasetKind, symbol, interval string) ([]month, error) {
	all, err := b.listAll(ctx, kind.listPrefix(symbol, interval))
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var months []month
	for _, key := range all.keys {
		value, ok := monthFromKey(key.key)
		if !ok || seen[value.String()] {
			continue
		}
		seen[value.String()] = true
		months = append(months, value)
	}
	sort.Slice(months, func(left, right int) bool { return months[left].before(months[right]) })
	return months, nil
}

func (b *httpBucket) archive(ctx context.Context, kind datasetKind, symbol, interval string, value month) (datasetArchive, error) {
	key := kind.key(symbol, interval, value)
	bytes, err := b.get(ctx, key)
	if err != nil {
		return datasetArchive{}, err
	}
	checksumText, err := b.get(ctx, key+".CHECKSUM")
	if err != nil {
		return datasetArchive{}, err
	}
	checksum, err := parseChecksum(string(checksumText))
	if err != nil {
		return datasetArchive{}, err
	}
	return datasetArchive{bytes: bytes, checksumHex: checksum}, nil
}

func parseChecksum(text string) (string, error) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return "", fmt.Errorf("checksum: empty checksum file")
	}
	first := fields[0]
	if len(first) != 64 || !allHex(first) {
		return "", fmt.Errorf("checksum: not a sha256: %q", first)
	}
	return strings.ToLower(first), nil
}

func allHex(text string) bool {
	for index := 0; index < len(text); index++ {
		char := text[index]
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f' || char >= 'A' && char <= 'F') {
			return false
		}
	}
	return true
}

func verifyChecksum(data []byte, expectedHex string) error {
	digest := sha256.Sum256(data)
	actual := hex.EncodeToString(digest[:])
	if actual != strings.ToLower(expectedHex) {
		return fmt.Errorf("checksum: expected %s, got %s", expectedHex, actual)
	}
	return nil
}

func extractCSV(archive datasetArchive, maxBytes int64) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(archive.bytes), int64(len(archive.bytes)))
	if err != nil {
		return "", fmt.Errorf("archive: %w", err)
	}
	var member *zip.File
	for _, file := range reader.File {
		if !file.FileInfo().IsDir() && strings.HasSuffix(file.Name, ".csv") {
			member = file
			break
		}
	}
	if member == nil {
		return "", fmt.Errorf("archive: no .csv member in the zip")
	}
	handle, err := member.Open()
	if err != nil {
		return "", fmt.Errorf("archive: %w", err)
	}
	defer handle.Close()
	data, err := io.ReadAll(io.LimitReader(handle, maxBytes+1))
	if err != nil {
		return "", fmt.Errorf("archive: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return "", fmt.Errorf("archive: member exceeds %d bytes", maxBytes)
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("archive: member is not UTF-8")
	}
	return string(data), nil
}
