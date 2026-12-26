package nebula

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"soapbox-server/internal/httpx"
)

const (
	xnAuthPrefix = "XN-HMAC-SHA256 "
	xnDateLayout = "20060102T150405Z"
	xnShortDate  = "20060102"
)

// VerifySignatureMiddleware verifies optional XN-HMAC-SHA256 request signatures
// when both accessKey and secret are configured. If either is empty, requests pass through.
func VerifySignatureMiddleware(accessKey, secret string, maxSkew time.Duration) func(http.Handler) http.Handler {
	return verifySignatureMiddlewareWithClock(accessKey, secret, maxSkew, time.Now)
}

func verifySignatureMiddlewareWithClock(accessKey, secret string, maxSkew time.Duration, nowFn func() time.Time) func(http.Handler) http.Handler {
	if accessKey == "" || secret == "" {
		return func(next http.Handler) http.Handler {
			return next
		}
	}
	if maxSkew <= 0 {
		maxSkew = 15 * time.Minute
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := strings.TrimSpace(r.Header.Get("XNAuthorisation"))
			if !strings.HasPrefix(authHeader, xnAuthPrefix) {
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
					"success": false,
					"message": "invalid_signature",
				})
				return
			}

			parts := parseAuthParams(strings.TrimPrefix(authHeader, xnAuthPrefix))
			credParts := strings.Split(parts["Credential"], "/")
			if len(credParts) != 3 || credParts[2] != "xn_request" {
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
					"success": false,
					"message": "invalid_signature",
				})
				return
			}

			if subtle.ConstantTimeCompare([]byte(credParts[0]), []byte(accessKey)) != 1 {
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
					"success": false,
					"message": "invalid_signature",
				})
				return
			}

			xnDate := strings.TrimSpace(r.Header.Get("x-xn-date"))
			reqTime, err := time.Parse(xnDateLayout, xnDate)
			if err != nil {
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
					"success": false,
					"message": "invalid_signature",
				})
				return
			}
			shortDate := reqTime.UTC().Format(xnShortDate)
			if credParts[1] != shortDate {
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
					"success": false,
					"message": "invalid_signature",
				})
				return
			}

			skew := nowFn().UTC().Sub(reqTime.UTC())
			if skew < 0 {
				skew = -skew
			}
			if skew > maxSkew {
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
					"success": false,
					"message": "invalid_signature",
				})
				return
			}

			body, err := io.ReadAll(r.Body)
			if err != nil {
				httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{
					"success": false,
					"message": "invalid_body",
				})
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))

			signedHeadersRaw := strings.TrimSpace(parts["SignedHeaders"])
			if signedHeadersRaw == "" {
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
					"success": false,
					"message": "invalid_signature",
				})
				return
			}
			signedHeaders := strings.Split(signedHeadersRaw, ";")
			for i := range signedHeaders {
				signedHeaders[i] = strings.ToLower(strings.TrimSpace(signedHeaders[i]))
			}

			expectedSig := computeXNSignature(r, body, signedHeaders, reqTime.UTC(), secret)
			gotSig := strings.ToLower(strings.TrimSpace(parts["Signature"]))
			if subtle.ConstantTimeCompare([]byte(gotSig), []byte(expectedSig)) != 1 {
				httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
					"success": false,
					"message": "invalid_signature",
				})
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func parseAuthParams(raw string) map[string]string {
	out := make(map[string]string)
	for _, seg := range strings.Split(raw, ",") {
		seg = strings.TrimSpace(seg)
		k, v, ok := strings.Cut(seg, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}

func computeXNSignature(r *http.Request, body []byte, signedHeaders []string, ts time.Time, secret string) string {
	uri := r.URL.EscapedPath()
	if uri == "" {
		uri = "/"
	}

	q := r.URL.Query()
	for k, vals := range q {
		sort.Strings(vals)
		q[k] = vals
	}
	canonicalQuery := canonicalQueryString(q)

	var headerBuf strings.Builder
	for _, h := range signedHeaders {
		var val string
		if h == "host" {
			val = strings.TrimSpace(r.Host)
		} else {
			vals := r.Header.Values(h)
			trimmed := make([]string, 0, len(vals))
			for _, v := range vals {
				trimmed = append(trimmed, strings.TrimSpace(v))
			}
			val = strings.Join(trimmed, ",")
		}
		headerBuf.WriteString(h)
		headerBuf.WriteByte(':')
		headerBuf.WriteString(val)
		headerBuf.WriteByte('\n')
	}

	signedHeadersStr := strings.Join(signedHeaders, ";")
	payloadHash := sha256Hex(body)
	canonicalReq := strings.Join([]string{
		r.Method,
		uri,
		canonicalQuery,
		headerBuf.String(),
		signedHeadersStr,
		payloadHash,
	}, "\n")

	xnDate := ts.UTC().Format(xnDateLayout)
	shortDate := ts.UTC().Format(xnShortDate)
	stringToSign := strings.Join([]string{
		"XN-HMAC-SHA256",
		xnDate,
		shortDate + "/xn_request",
		sha256Hex([]byte(canonicalReq)),
	}, "\n")

	kDate := hmacSHA256([]byte(secret), []byte(shortDate))
	kSigning := hmacSHA256(kDate, []byte("xn_request"))
	return hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))
}

func canonicalQueryString(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		ek := url.QueryEscape(k)
		for _, v := range q[k] {
			parts = append(parts, ek+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

func signXNRequest(r *http.Request, body []byte, accessKey, secret string, ts time.Time) {
	xnDate := ts.UTC().Format(xnDateLayout)
	shortDate := ts.UTC().Format(xnShortDate)
	r.Header.Set("x-xn-date", xnDate)
	if r.Host == "" && r.URL.Host != "" {
		r.Host = r.URL.Host
	}
	signedHeaders := []string{"host", "x-xn-date"}
	sig := computeXNSignature(r, body, signedHeaders, ts, secret)
	r.Header.Set("XNAuthorisation", xnAuthPrefix+"Credential="+accessKey+"/"+shortDate+"/xn_request, SignedHeaders="+strings.Join(signedHeaders, ";")+", Signature="+sig)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}
