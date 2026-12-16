package sync

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// bundleFormat is the version of what is inside a decrypted bundle.
const bundleFormat = 1

// maxBundleJSON is roughly how much session JSON goes into one bundle before
// a new one is started, so a first push of years of history doesn't make
// one huge file. Tests lower it.
var maxBundleJSON = 16 << 20

// maxDecoded caps how much a bundle may expand to when decompressed.
const maxDecoded = 1 << 30

// bundle is what gets compressed and encrypted. The machine name is only
// stored in here, never in the clear.
type bundle struct {
	Format      int               `json:"format"`
	MachineID   string            `json:"machine_id"`
	MachineName string            `json:"machine_name"`
	Created     time.Time         `json:"created"`
	Sessions    []json.RawMessage `json:"sessions"`
}

func encodeBundle(b *bundle, key *Key) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return key.Encrypt(buf.Bytes())
}

func decodeBundle(data []byte, key *Key) (*bundle, error) {
	plain, err := key.Decrypt(data)
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return nil, fmt.Errorf("decompress: %w", err)
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxDecoded+1))
	if err != nil {
		return nil, fmt.Errorf("decompress: %w", err)
	}
	if len(raw) > maxDecoded {
		return nil, errors.New("bundle is too large")
	}
	var b bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if b.Format != bundleFormat {
		return nil, fmt.Errorf("bundle format %d is not supported by this version (want %d); upgrade trailvault", b.Format, bundleFormat)
	}
	return &b, nil
}
