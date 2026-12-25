package instrumentation

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace"
	commonlog "opencsg.com/csghub-server/common/log"
)

const (
	spanRedactedValue          = "[REDACTED]"
	maxNestedURLRedactionDepth = 4
)

var (
	spanURLTextPattern = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"'<>]+`)
	spanRelPathPattern = regexp.MustCompile(`(^|[\s"'(\[{<=,;])([^\s"'<>()\[\]{},=;]*(?:/|%2[fF])[^\s"'<>()\[\]{},;]*(?:\?[^\s"'<>()\[\]{},]*)?(?:#[^\s"'<>()\[\]{},]*)?)`)
)

type redactingSpanProcessor struct {
	next trace.SpanProcessor
}

// NewRedactingSpanProcessor wraps next and redacts credential-bearing URLs,
// query parameters, and sensitive attributes before spans are recorded or exported.
func NewRedactingSpanProcessor(next trace.SpanProcessor) trace.SpanProcessor {
	return &redactingSpanProcessor{next: next}
}

func (p *redactingSpanProcessor) OnStart(parent context.Context, s trace.ReadWriteSpan) {
	if s != nil {
		if name := s.Name(); name != "" {
			if redactedName := redactSpanText(name); redactedName != name {
				s.SetName(redactedName)
			}
		}
		if redacted, changed := redactSpanAttributes(s.Attributes()); changed {
			s.SetAttributes(redacted...)
		}
	}
	if p.next != nil {
		p.next.OnStart(parent, s)
	}
}

func (p *redactingSpanProcessor) OnEnd(s trace.ReadOnlySpan) {
	if p.next == nil || s == nil {
		return
	}
	p.next.OnEnd(&redactingReadOnlySpan{ReadOnlySpan: s})
}

func (p *redactingSpanProcessor) Shutdown(ctx context.Context) error {
	if p.next != nil {
		return p.next.Shutdown(ctx)
	}
	return nil
}

func (p *redactingSpanProcessor) ForceFlush(ctx context.Context) error {
	if p.next != nil {
		return p.next.ForceFlush(ctx)
	}
	return nil
}

type redactingReadOnlySpan struct {
	trace.ReadOnlySpan
}

func (s *redactingReadOnlySpan) Name() string {
	return redactSpanText(s.ReadOnlySpan.Name())
}

func (s *redactingReadOnlySpan) Attributes() []attribute.KeyValue {
	attrs := s.ReadOnlySpan.Attributes()
	redacted, _ := redactSpanAttributes(attrs)
	return redacted
}

func (s *redactingReadOnlySpan) Links() []trace.Link {
	links := s.ReadOnlySpan.Links()
	if len(links) == 0 {
		return links
	}
	out := make([]trace.Link, len(links))
	for i, link := range links {
		out[i] = link
		if len(link.Attributes) > 0 {
			out[i].Attributes, _ = redactSpanAttributes(link.Attributes)
		}
	}
	return out
}

func (s *redactingReadOnlySpan) Events() []trace.Event {
	events := s.ReadOnlySpan.Events()
	if len(events) == 0 {
		return events
	}
	out := make([]trace.Event, len(events))
	for i, ev := range events {
		out[i] = ev
		out[i].Name = redactSpanText(ev.Name)
		if len(ev.Attributes) > 0 {
			out[i].Attributes, _ = redactSpanAttributes(ev.Attributes)
		}
	}
	return out
}

func (s *redactingReadOnlySpan) Status() trace.Status {
	st := s.ReadOnlySpan.Status()
	if st.Description != "" {
		st.Description = redactSpanText(st.Description)
	}
	return st
}

func redactSpanAttributes(attrs []attribute.KeyValue) ([]attribute.KeyValue, bool) {
	if len(attrs) == 0 {
		return attrs, false
	}
	var out []attribute.KeyValue
	changed := false
	for i, kv := range attrs {
		redacted, attrChanged := redactSpanAttribute(kv)
		if attrChanged && !changed {
			out = make([]attribute.KeyValue, len(attrs))
			copy(out[:i], attrs[:i])
			changed = true
		}
		if changed {
			out[i] = redacted
		}
	}
	if !changed {
		return attrs, false
	}
	return out, true
}

func redactSpanAttribute(kv attribute.KeyValue) (attribute.KeyValue, bool) {
	key := string(kv.Key)
	lowerKey := strings.ToLower(strings.TrimSpace(key))

	if isSensitiveSpanAttrKey(lowerKey) {
		switch kv.Value.Type() {
		case attribute.STRING:
			if kv.Value.AsString() == spanRedactedValue {
				return kv, false
			}
			return attribute.String(key, spanRedactedValue), true
		case attribute.STRINGSLICE:
			vals := kv.Value.AsStringSlice()
			redacted := make([]string, len(vals))
			for i := range redacted {
				redacted[i] = spanRedactedValue
			}
			return attribute.StringSlice(key, redacted), true
		default:
			return attribute.String(key, spanRedactedValue), true
		}
	}

	if isURLSpanAttrKey(lowerKey) {
		redactFn := redactSpanURL
		switch lowerKey {
		case "url.query":
			redactFn = redactSpanQueryAttr
		case "url.fragment":
			redactFn = redactSpanFragment
		}
		return redactSpanStringOrSlice(kv, redactFn)
	}

	return redactSpanStringOrSlice(kv, redactSpanText)
}

func redactSpanStringOrSlice(kv attribute.KeyValue, fn func(string) string) (attribute.KeyValue, bool) {
	switch kv.Value.Type() {
	case attribute.STRING:
		orig := kv.Value.AsString()
		redacted := fn(orig)
		if redacted == orig {
			return kv, false
		}
		return attribute.String(string(kv.Key), redacted), true
	case attribute.STRINGSLICE:
		orig := kv.Value.AsStringSlice()
		var out []string
		changed := false
		for i, v := range orig {
			r := fn(v)
			if r != v && !changed {
				out = make([]string, len(orig))
				copy(out[:i], orig[:i])
				changed = true
			}
			if changed {
				out[i] = r
			}
		}
		if !changed {
			return kv, false
		}
		return attribute.StringSlice(string(kv.Key), out), true
	default:
		return kv, false
	}
}

func isURLSpanAttrKey(lowerKey string) bool {
	switch lowerKey {
	case "url.full", "url.path", "url.query", "url.fragment", "http.target", "http.url":
		return true
	default:
		return false
	}
}

func isSensitiveSpanAttrKey(lowerKey string) bool {
	segment := lowerKey
	if idx := strings.LastIndexByte(lowerKey, '.'); idx >= 0 {
		segment = lowerKey[idx+1:]
	}
	if commonlog.IsSensitiveHeader(segment) {
		return true
	}
	normalized := normalizeSpanKey(segment)
	if strings.HasSuffix(normalized, "token") ||
		strings.HasSuffix(normalized, "apikey") ||
		strings.HasSuffix(normalized, "password") ||
		strings.HasSuffix(normalized, "secret") ||
		strings.HasSuffix(normalized, "credential") ||
		strings.HasSuffix(normalized, "credentials") {
		return true
	}
	switch normalized {
	case "token", "jwttoken", "jwt", "apikey", "accesstoken", "refreshtoken", "idtoken",
		"privatetoken", "personalaccesstoken", "authorization", "proxyauthorization", "auth", "authheader",
		"cookie", "setcookie", "password", "passwd", "secret", "clientsecret",
		"credential", "credentials", "signature", "sig", "xamzcredential", "xamzsecuritytoken",
		"gitlabshellapirequest":
		return true
	default:
		return false
	}
}

func isSensitiveSpanQueryParam(key string) bool {
	normalized := normalizeSpanKey(key)
	if isSensitiveSpanAttrKey(normalized) {
		return true
	}
	return normalized == "code" || normalized == "state"
}

func normalizeSpanKey(key string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, key)
}

func redactSpanURL(raw string) string {
	return redactSpanURLDepth(raw, 0)
}

func redactSpanURLDepth(raw string, depth int) string {
	if raw == "" {
		return ""
	}
	if depth > maxNestedURLRedactionDepth {
		return spanRedactedValue
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return spanRedactedValue
	}
	c := *parsed
	if c.User != nil {
		c.User = url.User(spanRedactedValue)
	}
	origPath := c.Path
	if redactedPath, changed := commonlog.RedactCredentialURLPath(parsed.EscapedPath()); changed {
		c.Path = redactedPath
		c.RawPath = ""
	} else if redactedPath, changed := commonlog.RedactCredentialURLPath(c.Path); changed {
		c.Path = redactedPath
		c.RawPath = ""
	}
	if c.Path != origPath {
		c.RawPath = ""
	}
	if c.RawQuery != "" {
		c.RawQuery = redactSpanQueryDepth(c.RawQuery, depth)
	}
	if c.Fragment != "" || c.RawFragment != "" {
		origFrag := c.RawFragment
		if origFrag == "" {
			origFrag = c.Fragment
		}
		if redactedFrag := redactSpanFragmentDepth(origFrag, depth); redactedFrag != origFrag {
			c.Fragment = redactedFrag
			c.RawFragment = ""
		}
	}
	return c.String()
}

func redactSpanPath(path string) string {
	if path == "" {
		return ""
	}
	if redacted, changed := commonlog.RedactCredentialURLPath(path); changed {
		return redacted
	}
	return path
}

func redactSpanFragment(raw string) string {
	return redactSpanFragmentDepth(raw, 0)
}

func redactSpanFragmentDepth(raw string, depth int) string {
	if raw == "" {
		return ""
	}
	if depth > maxNestedURLRedactionDepth {
		return spanRedactedValue
	}
	qIdx := strings.IndexByte(raw, '?')
	eqIdx := strings.IndexByte(raw, '=')
	// Route-style fragment (e.g. "/callback?code=...&next=/home?tab=1"):
	// '?' appears before any '=', so split route path and query at the first '?'.
	if qIdx >= 0 && (eqIdx < 0 || qIdx < eqIdx) {
		pathPart, queryPart := raw[:qIdx], raw[qIdx+1:]
		if strings.HasPrefix(pathPart, "/") || strings.Contains(pathPart, "/jwt/") || strings.Contains(pathPart, "/token/") {
			pathPart = redactSpanPath(pathPart)
		}
		queryPart = redactSpanQueryDepth(queryPart, depth)
		return commonlog.SafeText(pathPart + "?" + queryPart)
	}
	// Param-style fragment (e.g. "code=secret&next=/home?tab=1"):
	// '=' appears before any '?', so parse the full fragment as query parameters.
	redacted := raw
	if eqIdx >= 0 {
		redacted = redactSpanQueryDepth(redacted, depth)
	}
	if strings.HasPrefix(redacted, "/") || strings.Contains(redacted, "/jwt/") || strings.Contains(redacted, "/token/") {
		redacted = redactSpanPath(redacted)
	}
	return commonlog.SafeText(redacted)
}

func redactSpanQueryAttr(raw string) string {
	if raw == "" {
		return ""
	}
	hasPrefix := strings.HasPrefix(raw, "?")
	q := strings.TrimPrefix(raw, "?")
	redacted := redactSpanQuery(q)
	if hasPrefix {
		return "?" + redacted
	}
	return redacted
}

func redactSpanQuery(rawQuery string) string {
	return redactSpanQueryDepth(rawQuery, 0)
}

func redactSpanQueryDepth(rawQuery string, depth int) string {
	if rawQuery == "" {
		return ""
	}
	if depth > maxNestedURLRedactionDepth {
		return spanRedactedValue
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return spanRedactedValue
	}
	changed := false
	for k, vals := range values {
		if isSensitiveSpanQueryParam(k) {
			values[k] = []string{spanRedactedValue}
			changed = true
			continue
		}
		for i, v := range vals {
			redactedVal := redactSpanQueryParamValue(v, depth+1)
			if redactedVal != v {
				vals[i] = redactedVal
				changed = true
			}
		}
	}
	if !changed {
		return rawQuery
	}
	return values.Encode()
}

func redactSpanQueryParamValue(val string, depth int) string {
	if val == "" {
		return ""
	}
	candidate := val
	curDepth := depth
	for !hasUnescapedURLStructure(candidate) && looksPercentEncodedURL(candidate) {
		if curDepth > maxNestedURLRedactionDepth {
			return spanRedactedValue
		}
		unescaped, err := url.QueryUnescape(candidate)
		if err != nil {
			return spanRedactedValue
		}
		if unescaped == candidate {
			break
		}
		candidate = unescaped
		curDepth++
	}

	if looksLikeStandaloneNestedURL(candidate) {
		if curDepth > maxNestedURLRedactionDepth {
			return spanRedactedValue
		}
		redacted := commonlog.SafeText(redactSpanURLDepth(candidate, curDepth))
		if redacted == candidate {
			return val
		}
		return redacted
	}
	if strings.Contains(candidate, "://") || strings.Contains(candidate, "/") || strings.Contains(strings.ToLower(candidate), "%2f") {
		if curDepth > maxNestedURLRedactionDepth {
			return spanRedactedValue
		}
		redacted := redactSpanTextDepth(candidate, curDepth)
		if redacted == candidate {
			return val
		}
		return redacted
	}
	if safe := commonlog.SafeText(candidate); safe != candidate {
		return safe
	}
	return val
}

func looksPercentEncodedURL(val string) bool {
	if !strings.Contains(val, "%") {
		return false
	}
	lower := strings.ToLower(val)
	return strings.Contains(lower, "%3a%2f%2f") ||
		strings.Contains(lower, "%2f") ||
		strings.Contains(lower, "%3f") ||
		strings.Contains(lower, "%3d") ||
		strings.Contains(lower, "%40")
}

func hasUnescapedURLStructure(val string) bool {
	return looksLikeStandaloneNestedURL(val) || strings.Contains(val, "://") || strings.Contains(val, "/")
}

func looksLikeStandaloneNestedURL(val string) bool {
	if val == "" || strings.ContainsAny(val, " \t\r\n") {
		return false
	}
	if startsWithURLScheme(val) || strings.HasPrefix(val, "/") {
		return true
	}
	lower := strings.ToLower(val)
	return strings.Contains(lower, "/jwt/") ||
		strings.Contains(lower, "/token/") ||
		strings.Contains(val, "?") ||
		strings.Contains(val, "#")
}

func redactSpanText(value string) string {
	return redactSpanTextDepth(value, 0)
}

func redactSpanTextDepth(value string, depth int) string {
	if value == "" {
		return ""
	}
	if depth > maxNestedURLRedactionDepth {
		return spanRedactedValue
	}
	redacted := value
	if strings.Contains(redacted, "://") {
		redacted = spanURLTextPattern.ReplaceAllStringFunc(redacted, func(match string) string {
			return redactSpanTextURLDepth(match, depth)
		})
	}
	if strings.Contains(redacted, "/") || strings.Contains(strings.ToLower(redacted), "%2f") {
		redacted = spanRelPathPattern.ReplaceAllStringFunc(redacted, func(match string) string {
			return redactSpanTextRelativePathDepth(match, depth)
		})
	}
	return commonlog.SafeText(redacted)
}

func redactSpanTextURLDepth(match string, depth int) string {
	core, suffix := trimTrailingURLPunctuation(match)
	if core == "" {
		return match
	}
	return redactSpanURLDepth(core, depth) + suffix
}

func redactSpanTextRelativePathDepth(match string, depth int) string {
	sub := spanRelPathPattern.FindStringSubmatch(match)
	if len(sub) != 3 {
		return match
	}
	lead, token := sub[1], sub[2]
	if startsWithURLScheme(token) {
		return match
	}
	sepIdx := firstPathSepIndex(token)
	if sepIdx < 0 {
		return match
	}
	prefix, pathPart := token[:sepIdx], token[sepIdx:]
	core, suffix := trimTrailingURLPunctuation(pathPart)
	if core == "" || !mayContainURLCredential(core) {
		return match
	}
	return lead + prefix + redactSpanURLDepth(core, depth) + suffix
}

func startsWithURLScheme(token string) bool {
	idx := strings.Index(token, "://")
	if idx <= 0 {
		return false
	}
	return !strings.ContainsAny(token[:idx], "/?#")
}

func firstPathSepIndex(token string) int {
	best := strings.IndexByte(token, '/')
	for _, needle := range []string{"%2f", "%2F"} {
		if idx := strings.Index(token, needle); idx >= 0 && (best < 0 || idx < best) {
			best = idx
		}
	}
	return best
}

func mayContainURLCredential(candidate string) bool {
	if strings.ContainsAny(candidate, "?#") {
		return true
	}
	check := candidate
	if strings.Contains(check, "%") {
		if unescaped, err := url.PathUnescape(check); err == nil {
			check = unescaped
		} else {
			for _, seg := range strings.Split(candidate, "/") {
				if u, segErr := url.PathUnescape(seg); segErr == nil {
					if strings.EqualFold(u, "jwt") || strings.EqualFold(u, "token") {
						return true
					}
				}
			}
		}
	}
	lower := strings.ToLower(check)
	return strings.Contains(lower, "/jwt/") ||
		strings.Contains(lower, "/token/") ||
		strings.ContainsAny(check, "?#")
}

func trimTrailingURLPunctuation(raw string) (core, suffix string) {
	trimmed := strings.TrimRight(raw, ")]},.:")
	return trimmed, raw[len(trimmed):]
}
