package m115

import (
	"crypto/rand"
	"encoding/base64"
	"io"
)

type Key [16]byte

func GenerateKey() Key {
	key := Key{}
	_, _ = io.ReadFull(rand.Reader, key[:])
	return key
}

func Encode(input []byte, key Key) string {
	buf := make([]byte, 16+len(input))
	copy(buf, key[:])
	copy(buf[16:], input)
	xorTransform(buf[16:], xorDeriveKey(key[:], 4))
	reverseBytes(buf[16:])
	xorTransform(buf[16:], xorClientKey)
	return base64.StdEncoding.EncodeToString(rsaEncrypt(buf))
}

func Decode(input string, key Key) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(input)
	if err != nil {
		return nil, err
	}
	data = rsaDecrypt(data)
	if len(data) < 16 {
		return nil, io.ErrUnexpectedEOF
	}
	output := make([]byte, len(data)-16)
	copy(output, data[16:])
	xorTransform(output, xorDeriveKey(data[:16], 12))
	reverseBytes(output)
	xorTransform(output, xorDeriveKey(key[:], 4))
	return output, nil
}
