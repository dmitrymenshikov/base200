package sites

import (
	"fmt"
	"strings"
)

// Punycode parameters from RFC 3492.
const (
	punyBase        = 36
	punyTMin        = 1
	punyTMax        = 26
	punySkew        = 38
	punyDamp        = 700
	punyInitialBias = 72
	punyInitialN    = 0x80
)

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// NormalizeDomain turns a user-entered hostname (possibly in Unicode, e.g.
// "Пример.РФ") into the lowercase ASCII/punycode form used by nginx, certbot
// and DNS. ASCII domains are only trimmed and lowercased, so existing data
// stays byte-for-byte identical.
func NormalizeDomain(raw string) (string, error) {
	domain := strings.ToLower(strings.TrimSpace(raw))
	if domain == "" {
		return "", fmt.Errorf("invalid domain %q", raw)
	}
	labels := strings.Split(domain, ".")
	for i, label := range labels {
		if label == "" {
			return "", fmt.Errorf("invalid domain %q", raw)
		}
		if isASCII(label) {
			if strings.HasPrefix(label, "xn--") {
				if _, err := punycodeDecode(label[4:]); err != nil {
					return "", fmt.Errorf("invalid domain %q", raw)
				}
			}
			continue
		}
		encoded, err := punycodeEncode(label)
		if err != nil {
			return "", fmt.Errorf("invalid domain %q", raw)
		}
		labels[i] = "xn--" + encoded
	}
	return strings.Join(labels, "."), nil
}

// NormalizeAliases normalizes every alias the same way as NormalizeDomain.
func NormalizeAliases(aliases []string) ([]string, error) {
	out := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		norm, err := NormalizeDomain(alias)
		if err != nil {
			return nil, err
		}
		out = append(out, norm)
	}
	return out, nil
}

// NormalizeCanonicalHost normalizes an optional canonical hostname.
func NormalizeCanonicalHost(host string) (string, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", nil
	}
	return NormalizeDomain(host)
}

// ToUnicode decodes punycode labels for display in the panel. Labels that are
// not valid punycode are left intact so a bad record never breaks the UI.
func ToUnicode(domain string) string {
	labels := strings.Split(domain, ".")
	for i, label := range labels {
		lower := strings.ToLower(label)
		if !strings.HasPrefix(lower, "xn--") {
			continue
		}
		decoded, err := punycodeDecode(lower[4:])
		if err != nil || decoded == "" {
			continue
		}
		labels[i] = decoded
	}
	return strings.Join(labels, ".")
}

func punyEncodeDigit(d int) byte {
	if d < 26 {
		return byte('a' + d)
	}
	return byte('0' + d - 26)
}

func punyDecodeDigit(c byte) (int, bool) {
	switch {
	case c >= 'a' && c <= 'z':
		return int(c - 'a'), true
	case c >= 'A' && c <= 'Z':
		return int(c - 'A'), true
	case c >= '0' && c <= '9':
		return int(c-'0') + 26, true
	}
	return 0, false
}

func punyAdapt(delta, numPoints int, firstTime bool) int {
	if firstTime {
		delta /= punyDamp
	} else {
		delta /= 2
	}
	delta += delta / numPoints
	k := 0
	for delta > ((punyBase-punyTMin)*punyTMax)/2 {
		delta /= punyBase - punyTMin
		k += punyBase
	}
	return k + (punyBase-punyTMin+1)*delta/(delta+punySkew)
}

func punycodeEncode(label string) (string, error) {
	runes := []rune(label)
	out := make([]byte, 0, len(label)+8)
	basic := 0
	for _, r := range runes {
		if r < 0x80 {
			out = append(out, byte(r))
			basic++
		}
	}
	h := basic
	if basic > 0 {
		out = append(out, '-')
	}
	n := punyInitialN
	delta := 0
	bias := punyInitialBias
	for h < len(runes) {
		m := int(0x7fffffff)
		for _, r := range runes {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		if m-n > (0x7fffffff-delta)/(h+1) {
			return "", fmt.Errorf("punycode overflow")
		}
		delta += (m - n) * (h + 1)
		n = m
		for _, r := range runes {
			if int(r) < n {
				delta++
				if delta == 0 {
					return "", fmt.Errorf("punycode overflow")
				}
			}
			if int(r) == n {
				q := delta
				for k := punyBase; ; k += punyBase {
					t := k - bias
					if t < punyTMin {
						t = punyTMin
					} else if t > punyTMax {
						t = punyTMax
					}
					if q < t {
						break
					}
					out = append(out, punyEncodeDigit(t+(q-t)%(punyBase-t)))
					q = (q - t) / (punyBase - t)
				}
				out = append(out, punyEncodeDigit(q))
				bias = punyAdapt(delta, h+1, h == basic)
				delta = 0
				h++
			}
		}
		delta++
		n++
	}
	return string(out), nil
}

func punycodeDecode(input string) (string, error) {
	if input == "" {
		return "", fmt.Errorf("empty punycode label")
	}
	var out []rune
	pos := 0
	if delim := strings.LastIndexByte(input, '-'); delim >= 0 {
		for i := 0; i < delim; i++ {
			c := input[i]
			if c >= 0x80 {
				return "", fmt.Errorf("non-ascii punycode input")
			}
			out = append(out, rune(c))
		}
		pos = delim + 1
	}
	n := punyInitialN
	i := 0
	bias := punyInitialBias
	for pos < len(input) {
		oldi := i
		w := 1
		for k := punyBase; ; k += punyBase {
			if pos >= len(input) {
				return "", fmt.Errorf("truncated punycode")
			}
			digit, ok := punyDecodeDigit(input[pos])
			pos++
			if !ok {
				return "", fmt.Errorf("invalid punycode digit")
			}
			if digit > (0x7fffffff-i)/w {
				return "", fmt.Errorf("punycode overflow")
			}
			i += digit * w
			t := k - bias
			if t < punyTMin {
				t = punyTMin
			} else if t > punyTMax {
				t = punyTMax
			}
			if digit < t {
				break
			}
			if w > 0x7fffffff/(punyBase-t) {
				return "", fmt.Errorf("punycode overflow")
			}
			w *= punyBase - t
		}
		bias = punyAdapt(i-oldi, len(out)+1, oldi == 0)
		if i/(len(out)+1) > (0x10ffff - n) {
			return "", fmt.Errorf("punycode overflow")
		}
		n += i / (len(out) + 1)
		i %= len(out) + 1
		if n > 0x10ffff || (n >= 0xd800 && n <= 0xdfff) {
			return "", fmt.Errorf("invalid code point")
		}
		out = append(out, 0)
		copy(out[i+1:], out[i:])
		out[i] = rune(n)
		i++
	}
	return string(out), nil
}
