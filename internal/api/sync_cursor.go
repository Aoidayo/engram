package api

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
)

const syncCursorVersion = 1

var errSyncCursor = errors.New("invalid sync cursor")

func deriveSyncCursorKey(secret []byte) [32]byte {
	if len(secret) == 0 {
		secret = []byte("engram-development-sync-cursor-key")
	}
	return sha256.Sum256(append([]byte("engram-sync-cursor\x00"), secret...))
}

type syncCursorScope struct {
	deckID uint64
	userID uint64
	stream string
}

type syncCursorValue struct {
	scope syncCursorScope
	seq   uint64
}

func encodeSyncCursor(key [32]byte, value syncCursorValue) (string, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	// version, deck id, requesting user id, stream tag, sequence.
	plain := make([]byte, 1+8+8+1+8)
	plain[0] = syncCursorVersion
	binary.BigEndian.PutUint64(plain[1:9], value.scope.deckID)
	binary.BigEndian.PutUint64(plain[9:17], value.scope.userID)
	switch value.scope.stream {
	case "content":
		plain[17] = 1
	case "progress":
		plain[17] = 2
	default:
		return "", errSyncCursor
	}
	binary.BigEndian.PutUint64(plain[18:26], value.seq)
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, nonce, plain, []byte("engram-sync-cursor-v1"))
	token := append(nonce, sealed...)
	return base64.RawURLEncoding.EncodeToString(token), nil
}

func decodeSyncCursor(key [32]byte, token string) (syncCursorValue, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return syncCursorValue{}, errSyncCursor
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return syncCursorValue{}, errSyncCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return syncCursorValue{}, errSyncCursor
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte("engram-sync-cursor-v1"))
	if err != nil || len(plain) != 26 || plain[0] != syncCursorVersion {
		return syncCursorValue{}, errSyncCursor
	}
	scope := syncCursorScope{
		deckID: binary.BigEndian.Uint64(plain[1:9]),
		userID: binary.BigEndian.Uint64(plain[9:17]),
	}
	switch plain[17] {
	case 1:
		scope.stream = "content"
	case 2:
		scope.stream = "progress"
	default:
		return syncCursorValue{}, errSyncCursor
	}
	return syncCursorValue{scope: scope, seq: binary.BigEndian.Uint64(plain[18:26])}, nil
}
