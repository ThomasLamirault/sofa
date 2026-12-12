package runner

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
)

const redactedPlaceholder = "[REDACTED]"

// SecretRedactor redacts configured secret values (including JSON-escaped forms)
// from streaming byte chunks, holding a small tail window so secrets split across
// chunk boundaries never leak.
type SecretRedactor struct {
	secrets [][]byte
	maxLen  int
	pending []byte
}

func NewSecretRedactor(values []string) *SecretRedactor {
	seen := make(map[string]struct{}, len(values)*3)
	var secrets [][]byte
	maxLen := 0
	add := func(v string) {
		if v == "" {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		b := []byte(v)
		secrets = append(secrets, b)
		if len(b) > maxLen {
			maxLen = len(b)
		}
	}
	for _, v := range values {
		if v == "" {
			continue
		}
		add(v)
		if encoded, err := json.Marshal(v); err == nil && len(encoded) >= 2 {
			add(string(encoded[1 : len(encoded)-1]))
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err == nil {
			trimmed := strings.TrimSuffix(buf.String(), "\n")
			if len(trimmed) >= 2 {
				add(trimmed[1 : len(trimmed)-1])
			}
		}
	}
	// Replace longer secrets first to avoid partial substring matches.
	sort.Slice(secrets, func(i, j int) bool {
		return len(secrets[i]) > len(secrets[j])
	})
	return &SecretRedactor{
		secrets: secrets,
		maxLen:  maxLen,
	}
}

func (r *SecretRedactor) Process(chunk []byte) []byte {
	if len(r.secrets) == 0 {
		return append([]byte(nil), chunk...)
	}

	buf := append(r.pending, chunk...)
	buf = r.replaceAll(buf)

	// Keep up to maxLen-1 trailing bytes only if they could be a prefix of a secret.
	hold := r.tailHoldLen(buf)
	if hold > 0 {
		r.pending = append([]byte(nil), buf[len(buf)-hold:]...)
		return buf[:len(buf)-hold]
	}
	r.pending = nil
	return buf
}

func (r *SecretRedactor) Flush() []byte {
	if len(r.pending) == 0 {
		return nil
	}
	out := r.replaceAll(r.pending)
	r.pending = nil
	return out
}

func (r *SecretRedactor) replaceAll(data []byte) []byte {
	out := data
	for _, sec := range r.secrets {
		out = bytes.ReplaceAll(out, sec, []byte(redactedPlaceholder))
	}
	return out
}

func (r *SecretRedactor) tailHoldLen(data []byte) int {
	maxCheck := r.maxLen - 1
	if maxCheck > len(data) {
		maxCheck = len(data)
	}
	for n := maxCheck; n > 0; n-- {
		tail := data[len(data)-n:]
		for _, sec := range r.secrets {
			if len(sec) > n && bytes.HasPrefix(sec, tail) {
				return n
			}
		}
	}
	return 0
}
