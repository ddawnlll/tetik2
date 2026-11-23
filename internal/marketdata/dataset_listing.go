package marketdata

import (
	"encoding/xml"
	"fmt"
	"sort"
	"strings"
)

type listedKey struct {
	key  string
	size int64
}

type listing struct {
	prefixes   []string
	keys       []listedKey
	truncated  bool
	nextMarker string
}

type xmlListBucketResult struct {
	XMLName        xml.Name
	Code           string `xml:"Code"`
	Message        string `xml:"Message"`
	IsTruncated    bool   `xml:"IsTruncated"`
	NextMarker     string `xml:"NextMarker"`
	CommonPrefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
	Contents []struct {
		Key  string `xml:"Key"`
		Size int64  `xml:"Size"`
	} `xml:"Contents"`
}

func parseListing(text string) (listing, error) {
	var raw xmlListBucketResult
	if err := xml.Unmarshal([]byte(text), &raw); err != nil {
		return listing{}, fmt.Errorf("decode: bucket listing: %w", err)
	}
	if raw.XMLName.Local == "Error" || raw.Code != "" {
		code := raw.Code
		if code == "" {
			code = "unknown"
		}
		message := raw.Message
		if message == "" {
			message = "unknown"
		}
		return listing{}, fmt.Errorf("decode: bucket error %s: %s", code, message)
	}
	result := listing{truncated: raw.IsTruncated, nextMarker: raw.NextMarker}
	for _, prefix := range raw.CommonPrefixes {
		if prefix.Prefix != "" {
			result.prefixes = append(result.prefixes, prefix.Prefix)
		}
	}
	for _, content := range raw.Contents {
		if content.Key != "" {
			result.keys = append(result.keys, listedKey{key: content.Key, size: content.Size})
		}
	}
	return result, nil
}

func symbolFromPrefix(prefix string) (string, bool) {
	trimmed := strings.TrimSuffix(prefix, "/")
	index := strings.LastIndexByte(trimmed, '/')
	symbol := trimmed
	if index >= 0 {
		symbol = trimmed[index+1:]
	}
	if symbol == "" {
		return "", false
	}
	return symbol, true
}

// filterQuote keeps only symbols quoted in quote, in stable order.
func filterQuote(symbols []string, quote string) []string {
	kept := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if strings.HasSuffix(symbol, quote) {
			kept = append(kept, symbol)
		}
	}
	sort.Strings(kept)
	deduped := kept[:0]
	for _, symbol := range kept {
		if len(deduped) == 0 || deduped[len(deduped)-1] != symbol {
			deduped = append(deduped, symbol)
		}
	}
	return deduped
}

// monthFromKey extracts YYYY-MM from .../BTCUSDT-5m-2025-01.zip.
func monthFromKey(key string) (month, bool) {
	stem, ok := strings.CutSuffix(key, ".zip")
	if !ok || len(stem) < 8 {
		return month{}, false
	}
	head, tail := stem[:len(stem)-7], stem[len(stem)-7:]
	if !strings.HasSuffix(head, "-") {
		return month{}, false
	}
	value, err := parseMonth(tail)
	if err != nil {
		return month{}, false
	}
	return value, true
}
