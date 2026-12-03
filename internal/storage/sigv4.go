package storage

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	emptyPayloadSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	sigV4Algorithm     = "AWS4-HMAC-SHA256"
	sigV4ServiceS3     = "s3"
)

type sigV4Signer struct {
	accessKey string
	secretKey string
	region    string
	now       func() time.Time
}

func newSigV4Signer(accessKey, secretKey, region string) *sigV4Signer {
	return &sigV4Signer{
		accessKey: accessKey,
		secretKey: secretKey,
		region:    region,
		now:       time.Now,
	}
}

func (s *sigV4Signer) Sign(req *http.Request, payloadSHA256 string) {
	if payloadSHA256 == "" {
		payloadSHA256 = emptyPayloadSHA256
	}
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadSHA256)

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}

	canonicalHeaders, signedHeaders := buildCanonicalHeaders(req.Header, host)
	canonicalURI := buildCanonicalURI(req.URL.Path)
	canonicalQuery := buildCanonicalQuery(req.URL.Query())

	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadSHA256,
	}, "\n")

	reqHash := sha256.Sum256([]byte(canonicalReq))
	scope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, s.region, sigV4ServiceS3)
	stringToSign := strings.Join([]string{
		sigV4Algorithm,
		amzDate,
		scope,
		hex.EncodeToString(reqHash[:]),
	}, "\n")

	signingKey := deriveSigningKey(s.secretKey, dateStamp, s.region, sigV4ServiceS3)
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	authHeader := fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		sigV4Algorithm, s.accessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)
}

func deriveSigningKey(secretKey, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func buildCanonicalURI(rawPath string) string {
	if rawPath == "" {
		return "/"
	}
	parts := strings.Split(rawPath, "/")
	for i, p := range parts {
		parts[i] = awsURIEncode(p)
	}
	res := strings.Join(parts, "/")
	if !strings.HasPrefix(res, "/") {
		return "/" + res
	}
	return res
}

func buildCanonicalQuery(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	type kv struct{ k, v string }
	var pairs []kv
	for k, vals := range values {
		ek := awsURIEncode(k)
		for _, v := range vals {
			pairs = append(pairs, kv{k: ek, v: awsURIEncode(v)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.k + "=" + p.v
	}
	return strings.Join(out, "&")
}

func buildCanonicalHeaders(h http.Header, host string) (canonicalHeaders string, signedHeaders string) {
	headerMap := map[string]string{
		"host": collapseSpaces(host),
	}
	for k, vals := range h {
		lk := strings.ToLower(k)
		if lk == "authorization" || lk == "user-agent" || lk == "accept-encoding" || lk == "content-length" {
			continue
		}
		if lk == "host" || lk == "content-type" || lk == "if-none-match" ||
			strings.HasPrefix(lk, "x-amz-") || strings.HasPrefix(lk, "x-oss-") {
			trimmed := make([]string, len(vals))
			for i, v := range vals {
				trimmed[i] = collapseSpaces(v)
			}
			headerMap[lk] = strings.Join(trimmed, ",")
		}
	}

	keys := make([]string, 0, len(headerMap))
	for k := range headerMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(':')
		b.WriteString(headerMap[k])
		b.WriteByte('\n')
	}
	return b.String(), strings.Join(keys, ";")
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func awsURIEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
