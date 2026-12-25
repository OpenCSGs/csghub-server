package log

import (
	"net/url"
	"strings"
)

const redactedPathPlaceholder = "[REDACTED]"

// RedactCredentialURLPath redacts credential segments from URL paths in a single
// linear O(N) pass, preserving raw '/' segment boundaries so percent-encoded
// slashes (%2F) inside a credential segment cannot bypass redaction, while
// unescaping each segment individually so mixed-encoded route keywords
// (e.g. /api/v1/t%6Fken/secret%2Fslash/quotas) and slash-merged encoded
// segments (e.g. /api/v1/token%2Fsecret%2Fslash/quotas) are also redacted
// fail-closed.
//
// Safe routes (/internal/token/verify, /internal/token/quotas,
// /internal/jwt/verify, /jwt/token, and unambiguous 2-segment app token routes
// such as /api/v1/token/git/my-token) are preserved unchanged.
func RedactCredentialURLPath(rawPath string) (string, bool) {
	if rawPath == "" {
		return "", false
	}
	rawSegs := strings.Split(rawPath, "/")
	n := len(rawSegs)

	decoded := make([]string, n)
	decodeErr := make([]bool, n)
	hasEmbeddedSlash := make([]bool, n)
	nonEmptyPos := make([]int, 0, n)

	for i, seg := range rawSegs {
		if seg != "" {
			nonEmptyPos = append(nonEmptyPos, i)
		}
		u, err := url.PathUnescape(seg)
		if err != nil {
			decoded[i] = seg
			decodeErr[i] = true
		} else {
			decoded[i] = u
			if strings.ContainsRune(u, '/') {
				hasEmbeddedSlash[i] = true
			}
		}
	}

	if isSafeInternalCredentialPath(decoded, hasEmbeddedSlash, nonEmptyPos) {
		return rawPath, false
	}

	buildPrefix := func(limit int) []string {
		out := make([]string, 0, limit+4)
		for i := 0; i < limit; i++ {
			if decodeErr[i] {
				out = append(out, rawSegs[i])
			} else {
				out = append(out, decoded[i])
			}
		}
		return out
	}

	appendEmpty := func(out []string, count int) []string {
		for i := 0; i < count; i++ {
			out = append(out, "")
		}
		return out
	}

	for idx, segIdx := range nonEmptyPos {
		rem := nonEmptyPos[idx+1:]

		// Case 1: A single raw segment unescapes to contain literal '/' alongside a
		// "token" or "jwt" sub-segment (e.g. /api/v1/token%2Fsecret%2Fslash/quotas
		// or %2Fapi%2Fv1%2Ftoken%2Fsecret%2Fquotas). Fail closed conservatively.
		if hasEmbeddedSlash[segIdx] && hasCredentialSubSegment(decoded[segIdx]) {
			out := buildPrefix(segIdx)
			out = append(out, redactedPathPlaceholder)
			tailStart := segIdx + 1
			if len(rem) > 0 {
				lastIdx := rem[len(rem)-1]
				if !hasEmbeddedSlash[lastIdx] && strings.EqualFold(decoded[lastIdx], "quotas") {
					out = append(out, decoded[lastIdx])
				}
				tailStart = lastIdx + 1
			}
			out = appendEmpty(out, n-tailStart)
			return strings.Join(out, "/"), true
		}

		if len(rem) == 0 {
			continue
		}

		seg := decoded[segIdx]
		if strings.EqualFold(seg, "jwt") {
			firstIdx := rem[0]
			lastIdx := rem[len(rem)-1]
			out := buildPrefix(segIdx + 1)
			out = appendEmpty(out, firstIdx-(segIdx+1))
			out = append(out, redactedPathPlaceholder)
			out = appendEmpty(out, n-(lastIdx+1))
			return strings.Join(out, "/"), true
		}

		if strings.EqualFold(seg, "token") {
			firstIdx := rem[0]
			lastIdx := rem[len(rem)-1]
			keepQuotas := len(rem) >= 2 && !hasEmbeddedSlash[lastIdx] && strings.EqualFold(decoded[lastIdx], "quotas")
			isSingleCred := len(rem) == 1
			hasAmbiguousSlash := len(rem) == 2 && (hasEmbeddedSlash[firstIdx] || hasEmbeddedSlash[lastIdx])

			if !isSingleCred && !keepQuotas && !hasAmbiguousSlash {
				// Preserve unambiguous non-credential routes such as /api/v1/token/git/my-token.
				continue
			}

			out := buildPrefix(segIdx + 1)
			out = appendEmpty(out, firstIdx-(segIdx+1))
			out = append(out, redactedPathPlaceholder)
			if keepQuotas {
				prevQuotasIdx := rem[len(rem)-2]
				out = appendEmpty(out, lastIdx-(prevQuotasIdx+1))
				out = append(out, decoded[lastIdx])
			}
			out = appendEmpty(out, n-(lastIdx+1))
			return strings.Join(out, "/"), true
		}
	}

	return rawPath, false
}

func hasCredentialSubSegment(decodedSeg string) bool {
	for _, sub := range strings.Split(decodedSeg, "/") {
		if strings.EqualFold(sub, "token") || strings.EqualFold(sub, "jwt") {
			return true
		}
	}
	return false
}

func isSafeInternalCredentialPath(decoded []string, hasEmbeddedSlash []bool, nonEmptyPos []int) bool {
	n := len(nonEmptyPos)
	if n < 2 {
		return false
	}
	for _, pos := range nonEmptyPos {
		if hasEmbeddedSlash[pos] {
			return false
		}
	}
	hasEarlierCred := func(limit int) bool {
		for i := 0; i < limit; i++ {
			seg := decoded[nonEmptyPos[i]]
			if strings.EqualFold(seg, "token") || strings.EqualFold(seg, "jwt") {
				return true
			}
		}
		return false
	}
	if n >= 3 && strings.EqualFold(decoded[nonEmptyPos[n-3]], "internal") {
		secondLast := decoded[nonEmptyPos[n-2]]
		last := decoded[nonEmptyPos[n-1]]
		if (strings.EqualFold(secondLast, "token") && (strings.EqualFold(last, "verify") || strings.EqualFold(last, "quotas"))) ||
			(strings.EqualFold(secondLast, "jwt") && strings.EqualFold(last, "verify")) {
			return !hasEarlierCred(n - 3)
		}
	}
	if strings.EqualFold(decoded[nonEmptyPos[n-2]], "jwt") && strings.EqualFold(decoded[nonEmptyPos[n-1]], "token") {
		return !hasEarlierCred(n - 2)
	}
	return false
}
