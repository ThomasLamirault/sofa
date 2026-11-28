package runner

import (
	"bytes"
	"sort"
)

const redactedPlaceholder = "[REDACTED]"

// SecretRedactor redacts configured secret values from streaming byte chunks,
// holding a small tail window so secrets split across chunk boundaries never leak.
type SecretRedactor struct {
	secrets [][]byte
	maxLen  int
	pending []byte
}

func NewSecretRedactor(values []string) *SecretRedactor {
	seen := make(map[string]struct{}, len(values))
	var secrets [][]byte
	maxLen := 0
	for _, v := range values {
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		b := []byte(v)
		secrets = append(secrets, b)
		if len(b) > maxLen {
			maxLen = len(b)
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
