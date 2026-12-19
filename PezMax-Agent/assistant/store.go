package assistant

import (
	cryptorand "crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Connection is the storage seam consumed by this package. It is the exact
// subset of GoAdmin's db.Connection used by the assistant store, so any
// db.Connection value satisfies it at deployment. Keeping the interface local
// lets the package compile and test without requiring shared go.mod updates.
type Connection interface {
	Query(query string, args ...interface{}) ([]map[string]interface{}, error)
	Exec(query string, args ...interface{}) (sql.Result, error)
	QueryWithTx(tx *sql.Tx, query string, args ...interface{}) ([]map[string]interface{}, error)
	ExecWithTx(tx *sql.Tx, query string, args ...interface{}) (sql.Result, error)
	BeginTx() *sql.Tx
}

// Option configures optional test seams without altering production defaults.
type Option func(*Store)

// WithAllowLoopback permits http/https URLs targeting loopback only when tests
// explicitly opt in. Production defaults reject loopback and private hosts.
func WithAllowLoopback() Option {
	return func(s *Store) { s.allowLoopback = true }
}

// WithClock injects a clock for deterministic updatedAt values in tests.
func WithClock(clock Clock) Option {
	return func(s *Store) {
		if clock != nil {
			s.clock = clock
		}
	}
}

// WithRandom injects the randomness source used for opaque IDs and AES-GCM
// nonces. Tests may control it; production uses crypto/rand.
func WithRandom(reader io.Reader) Option {
	return func(s *Store) {
		if reader != nil {
			s.random = reader
		}
	}
}

// Store is the single-writer persistence core for assistant v1 in the
// assistant's own private database. There is deliberately no default DSN or
// production connection fallback: deployment must inject the private database
// connection. All SQL is issued through that injected Connection (which any
// GoAdmin db.Connection satisfies); mutation methods additionally serialize
// in-process and use conditional SQL guards so a second writer cannot acquire
// the same conversation lease even if a race reaches SQL.
type Store struct {
	conn Connection

	// mu serializes state transitions within this single Go control point.
	// SQL guards (owner, version, active writer) remain the database defense.
	mu sync.Mutex

	clock         Clock
	random        io.Reader
	allowLoopback bool

	// memoryKeys holds non-persistent API keys for remember=false. The map is
	// unexported, never serialized, and overwritten byte slices are cleared.
	// Go cannot guarantee mlock, so this is best-effort protected process
	// memory until the key is cleared or the process exits.
	memoryKeys map[int64][]byte
}

// NewStore validates the connection and creates the persistence core.
func NewStore(conn Connection, opts ...Option) (*Store, error) {
	if conn == nil {
		return nil, fmt.Errorf("assistant database connection is required")
	}
	store := &Store{
		conn:       conn,
		clock:      defaultClock(),
		random:     cryptorand.Reader,
		memoryKeys: make(map[int64][]byte),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(store)
		}
	}
	return store, nil
}

func (s *Store) nowString() string {
	return s.clock().UTC().Format(time.RFC3339Nano)
}

func (s *Store) newOpaqueID(prefix string) (string, error) {
	buf := make([]byte, 16)
	if _, err := io.ReadFull(s.random, buf); err != nil {
		return "", fmt.Errorf("assistant random source: %w", err)
	}
	return prefix + hex.EncodeToString(buf), nil
}

func scanString(row map[string]any, key string) string {
	value, ok := row[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	case time.Time:
		return typed.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(typed)
	}
}

func scanInt64(row map[string]any, key string) int64 {
	value, ok := row[key]
	if !ok || value == nil {
		return 0
	}
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case uint64:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return parsed
		}
	case []byte:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(string(typed)), 10, 64)
		return parsed
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return parsed
	}
	return 0
}

func scanBool(row map[string]any, key string) bool {
	value, ok := row[key]
	if !ok || value == nil {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case int64:
		return typed != 0
	case int:
		return typed != 0
	case string:
		return typed == "true" || typed == "t" || typed == "1"
	case []byte:
		return scanBool(map[string]any{key: string(typed)}, key)
	}
	return false
}

func scanNullableString(row map[string]any, key string) string {
	value, ok := row[key]
	if !ok || value == nil {
		return ""
	}
	return scanString(row, key)
}

func encodeJSON(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func runeCount(value string) int {
	return len([]rune(value))
}

func hasControlCharacters(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
