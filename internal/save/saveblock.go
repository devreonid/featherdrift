package save

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/ulikunitz/xz/lzma"
)

const (
	saveBlockHeaderSize = 32
	saveHashInitVal     = uint32(0x04c11db7)
	secondsPerWeek      = int64(604800)
)

// ParseSaveBlockXXTEAKey decodes a 32-char hex string into 4 little-endian XXTEA key words.
func ParseSaveBlockXXTEAKey(hexKey string) ([4]uint32, bool, error) {
	var key [4]uint32
	trimmed := strings.TrimSpace(hexKey)
	if trimmed == "" {
		return key, false, nil
	}
	raw, err := hex.DecodeString(trimmed)
	if err != nil || len(raw) != 16 {
		return key, false, errors.New("SAVE_BLOCK_XXTEA_KEY must be 32 valid hex characters")
	}
	for i := 0; i < 4; i++ {
		key[i] = binary.LittleEndian.Uint32(raw[i*4 : (i+1)*4])
	}
	return key, true, nil
}

type rivalWeeklyTemplate struct {
	AccountID    string
	NebulaPubKey string
	BaseScores   [5]int
}

var builtInRivals = map[string]rivalWeeklyTemplate{
	"rovio-rival-100000000000002": {
		AccountID:    "rovio-rival-100000000000002",
		NebulaPubKey: "dummy-team-1-leader",
		BaseScores:   [5]int{28400, 26100, 24900, 25600, 23200},
	},
	"rovio-rival-100000000000003": {
		AccountID:    "rovio-rival-100000000000003",
		NebulaPubKey: "dummy-team-2-leader",
		BaseScores:   [5]int{24500, 22800, 21400, 21900, 19600},
	},
	"rovio-rival-100000000000004": {
		AccountID:    "rovio-rival-100000000000004",
		NebulaPubKey: "dummy-team-3-leader",
		BaseScores:   [5]int{20600, 19200, 18100, 17900, 16500},
	},
	"rovio-rival-100000000000005": {
		AccountID:    "rovio-rival-100000000000005",
		NebulaPubKey: "dummy-team-4-leader",
		BaseScores:   [5]int{17400, 16100, 15200, 14300, 13400},
	},
}

type rivalCacheKey struct {
	accountID string
	key       [4]uint32
}

var (
	rivalCacheMu   sync.RWMutex
	rivalCacheWeek int64 = -1
	rivalCache           = make(map[rivalCacheKey]string)
)

// BuildRivalWeeklySave generates (or returns cached) encoded SaveData for a built-in rival.
func BuildRivalWeeklySave(key [4]uint32, accountID string, now time.Time) (string, bool) {
	tpl, ok := builtInRivals[accountID]
	if !ok {
		return "", false
	}

	week := now.UTC().Unix() / secondsPerWeek
	ck := rivalCacheKey{accountID: accountID, key: key}

	rivalCacheMu.RLock()
	if rivalCacheWeek == week {
		if cached, hit := rivalCache[ck]; hit {
			rivalCacheMu.RUnlock()
			return cached, true
		}
	}
	rivalCacheMu.RUnlock()

	var scores [5]int
	for i := 0; i < 5; i++ {
		h := fnv.New32a()
		_, _ = fmt.Fprintf(h, "%s:%d:%d", accountID, week, i)
		jitter := int(h.Sum32()%1700) - 850
		scores[i] = max(1000, tpl.BaseScores[i]+jitter)
	}

	encoded, err := EncodeFriendSaveBlock(key, tpl.NebulaPubKey, now.UTC().Unix(), scores)
	if err != nil {
		return "", false
	}

	rivalCacheMu.Lock()
	if rivalCacheWeek != week {
		rivalCacheWeek = week
		rivalCache = make(map[rivalCacheKey]string)
	}
	rivalCache[ck] = encoded
	rivalCacheMu.Unlock()

	return encoded, true
}

// EncodeFriendSaveBlock encodes Weekly Tournament XML into the RCS SaveBlock format.
func EncodeFriendSaveBlock(key [4]uint32, nebulaPubKey string, activationUnix int64, weeklyScores [5]int) (string, error) {
	totalScore := 0
	for _, s := range weeklyScores {
		totalScore += s
	}

	xmlStr := fmt.Sprintf(
		`<Save iVersion="16" iTimestamp="%d"><PlayerInfo CNebulaPublicKey="%s" uLastWeeklyEventActivation="%d" iLastWeeklyTotalScore="%d" iCurrentWeeklyEventHighScores0="%d" iCurrentWeeklyEventHighScores1="%d" iCurrentWeeklyEventHighScores2="%d" iCurrentWeeklyEventHighScores3="%d" iCurrentWeeklyEventHighScores4="%d" /></Save>`,
		activationUnix,
		xmlEscapeAttr(nebulaPubKey),
		activationUnix,
		totalScore,
		weeklyScores[0],
		weeklyScores[1],
		weeklyScores[2],
		weeklyScores[3],
		weeklyScores[4],
	)
	xmlBytes := append([]byte(xmlStr), 0)

	hash := jenkinsLookup2(xmlBytes, saveHashInitVal)

	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	if _, err := zw.Write(xmlBytes); err != nil {
		_ = zw.Close()
		return "", fmt.Errorf("zlib write: %w", err)
	}
	if err := zw.Close(); err != nil {
		return "", fmt.Errorf("zlib close: %w", err)
	}
	zlibBytes := zbuf.Bytes()

	paddedLen := (len(zlibBytes) + 3) &^ 3
	if paddedLen < 8 {
		paddedLen = 8
	}
	padded := make([]byte, paddedLen)
	copy(padded, zlibBytes)
	encrypted := xxteaEncrypt(padded, key)

	saveBlock := make([]byte, saveBlockHeaderSize+len(encrypted))
	binary.LittleEndian.PutUint32(saveBlock[8:12], uint32(len(xmlBytes)))
	binary.LittleEndian.PutUint32(saveBlock[12:16], uint32(len(zlibBytes)))
	binary.LittleEndian.PutUint32(saveBlock[24:28], hash)
	binary.LittleEndian.PutUint32(saveBlock[28:32], saveBlockHeaderSize)
	copy(saveBlock[saveBlockHeaderSize:], encrypted)

	lzmaBytes, err := lzmaCompressRCS(saveBlock)
	if err != nil {
		return "", fmt.Errorf("lzma compress: %w", err)
	}
	return base64.URLEncoding.EncodeToString(lzmaBytes), nil
}

// DecodeFriendSaveBlock decodes an RCS SaveBlock string and verifies its Jenkins lookup2 hash.
func DecodeFriendSaveBlock(key [4]uint32, encoded string) ([]byte, error) {
	lzmaBytes, err := base64.URLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("base64 decode: %w", err)
	}

	saveBlock, err := lzmaDecompressRCS(lzmaBytes)
	if err != nil {
		return nil, fmt.Errorf("lzma decompress: %w", err)
	}
	if len(saveBlock) < saveBlockHeaderSize {
		return nil, errors.New("saveblock too short")
	}

	uncompSize := binary.LittleEndian.Uint32(saveBlock[8:12])
	compSize := binary.LittleEndian.Uint32(saveBlock[12:16])
	expectedHash := binary.LittleEndian.Uint32(saveBlock[24:28])
	dataOffset := binary.LittleEndian.Uint32(saveBlock[28:32])

	if int(dataOffset) > len(saveBlock) {
		return nil, errors.New("invalid saveblock data offset")
	}
	encPayload := saveBlock[dataOffset:]
	if len(encPayload) < 8 || len(encPayload)%4 != 0 {
		return nil, errors.New("invalid encrypted payload length")
	}
	plain := xxteaDecrypt(encPayload, key)
	if int(compSize) > len(plain) {
		return nil, errors.New("compressed size exceeds decrypted payload")
	}

	zr, err := zlib.NewReader(bytes.NewReader(plain[:compSize]))
	if err != nil {
		return nil, fmt.Errorf("zlib open: %w", err)
	}
	defer func() { _ = zr.Close() }()

	xmlBytes, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("zlib read: %w", err)
	}
	if uint32(len(xmlBytes)) != uncompSize {
		return nil, fmt.Errorf("uncompressed size mismatch: got %d want %d", len(xmlBytes), uncompSize)
	}
	if actual := jenkinsLookup2(xmlBytes, saveHashInitVal); actual != expectedHash {
		return nil, fmt.Errorf("hash mismatch: got 0x%08x want 0x%08x", actual, expectedHash)
	}
	return xmlBytes, nil
}

func lzmaCompressRCS(src []byte) ([]byte, error) {
	var buf bytes.Buffer
	cfg := lzma.WriterConfig{
		Properties:   &lzma.Properties{LC: 3, LP: 0, PB: 2},
		DictCap:      16384,
		SizeInHeader: true,
		Size:         int64(len(src)),
		EOSMarker:    true,
	}
	w, err := cfg.NewWriter(&buf)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(src); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func lzmaDecompressRCS(src []byte) ([]byte, error) {
	r, err := lzma.NewReader(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func xxteaEncrypt(data []byte, key [4]uint32) []byte {
	n := len(data) / 4
	v := make([]uint32, n)
	for i := 0; i < n; i++ {
		v[i] = binary.LittleEndian.Uint32(data[i*4 : (i+1)*4])
	}

	const delta = uint32(0x9e3779b9)
	rounds := 6 + 52/n
	var sum uint32
	z := v[n-1]
	for q := 0; q < rounds; q++ {
		sum += delta
		e := (sum >> 2) & 3
		for p := 0; p < n-1; p++ {
			y := v[p+1]
			mx := (((z >> 5) ^ (y << 2)) + ((y >> 3) ^ (z << 4))) ^ ((sum ^ y) + (key[(uint32(p)&3)^e] ^ z))
			v[p] += mx
			z = v[p]
		}
		y := v[0]
		mx := (((z >> 5) ^ (y << 2)) + ((y >> 3) ^ (z << 4))) ^ ((sum ^ y) + (key[(uint32(n-1)&3)^e] ^ z))
		v[n-1] += mx
		z = v[n-1]
	}

	out := make([]byte, len(data))
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint32(out[i*4:(i+1)*4], v[i])
	}
	return out
}

func xxteaDecrypt(data []byte, key [4]uint32) []byte {
	n := len(data) / 4
	v := make([]uint32, n)
	for i := 0; i < n; i++ {
		v[i] = binary.LittleEndian.Uint32(data[i*4 : (i+1)*4])
	}

	const delta = uint32(0x9e3779b9)
	rounds := 6 + 52/n
	sum := uint32(rounds) * delta
	y := v[0]
	for sum != 0 {
		e := (sum >> 2) & 3
		for p := n - 1; p > 0; p-- {
			z := v[p-1]
			mx := (((z >> 5) ^ (y << 2)) + ((y >> 3) ^ (z << 4))) ^ ((sum ^ y) + (key[(uint32(p)&3)^e] ^ z))
			v[p] -= mx
			y = v[p]
		}
		z := v[n-1]
		mx := (((z >> 5) ^ (y << 2)) + ((y >> 3) ^ (z << 4))) ^ ((sum ^ y) + (key[e] ^ z))
		v[0] -= mx
		y = v[0]
		sum -= delta
	}

	out := make([]byte, len(data))
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint32(out[i*4:(i+1)*4], v[i])
	}
	return out
}

func jenkinsLookup2(data []byte, initval uint32) uint32 {
	mix := func(a, b, c uint32) (uint32, uint32, uint32) {
		a -= b; a -= c; a ^= c >> 13
		b -= c; b -= a; b ^= a << 8
		c -= a; c -= b; c ^= b >> 13
		a -= b; a -= c; a ^= c >> 12
		b -= c; b -= a; b ^= a << 16
		c -= a; c -= b; c ^= b >> 5
		a -= b; a -= c; a ^= c >> 3
		b -= c; b -= a; b ^= a << 10
		c -= a; c -= b; c ^= b >> 15
		return a, b, c
	}

	a := uint32(0x9e3779b9)
	b := uint32(0x9e3779b9)
	c := initval
	n := len(data)
	i := 0
	for n-i >= 12 {
		a += binary.LittleEndian.Uint32(data[i : i+4])
		b += binary.LittleEndian.Uint32(data[i+4 : i+8])
		c += binary.LittleEndian.Uint32(data[i+8 : i+12])
		a, b, c = mix(a, b, c)
		i += 12
	}

	c += uint32(n)
	switch n - i {
	case 11:
		c += uint32(data[i+10]) << 24
		fallthrough
	case 10:
		c += uint32(data[i+9]) << 16
		fallthrough
	case 9:
		c += uint32(data[i+8]) << 8
		fallthrough
	case 8:
		b += uint32(data[i+7]) << 24
		fallthrough
	case 7:
		b += uint32(data[i+6]) << 16
		fallthrough
	case 6:
		b += uint32(data[i+5]) << 8
		fallthrough
	case 5:
		b += uint32(data[i+4])
		fallthrough
	case 4:
		a += uint32(data[i+3]) << 24
		fallthrough
	case 3:
		a += uint32(data[i+2]) << 16
		fallthrough
	case 2:
		a += uint32(data[i+1]) << 8
		fallthrough
	case 1:
		a += uint32(data[i])
	}

	_, _, c = mix(a, b, c)
	return c
}

func xmlEscapeAttr(s string) string {
	var b bytes.Buffer
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '"':
			b.WriteString("&quot;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
