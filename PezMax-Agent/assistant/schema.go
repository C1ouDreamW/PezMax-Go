package assistant

import (
	"fmt"
	"strings"
)

// SchemaSQL defines the assistant-private schema only: the owner identity
// mapping plus the five owner-scoped assistant state tables. It deliberately
// contains no platform business tables and no cross-database foreign keys.
// Existing profile/conversation/model rows keep their owner-scoped columns so
// migrated assistant data remains readable; their owner IDs are internal IDs
// allocated by EnsureOwner, never platform user IDs accepted from a request.
const SchemaSQL = `CREATE TABLE IF NOT EXISTS assistant_owner (
	owner_id bigint PRIMARY KEY,
	issuer text NOT NULL,
	subject text NOT NULL,
	created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
	CONSTRAINT uk_assistant_owner_identity UNIQUE (issuer, subject)
);

CREATE TABLE IF NOT EXISTS ptmj_assistant_profile (
	user_id bigint PRIMARY KEY,
	major varchar(80) NOT NULL DEFAULT '',
	grade varchar(40) NOT NULL DEFAULT '',
	subjects text NOT NULL DEFAULT '[]',
	goal varchar(500) NOT NULL DEFAULT '',
	preferences text NOT NULL DEFAULT '{}',
	revision bigint NOT NULL DEFAULT 0,
	updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ptmj_assistant_conversation (
	id varchar(64) PRIMARY KEY,
	user_id bigint NOT NULL,
	title varchar(120) NOT NULL DEFAULT '新会话',
	workspace varchar(80) NOT NULL DEFAULT 'global',
	state varchar(16) NOT NULL DEFAULT 'idle',
	version bigint NOT NULL DEFAULT 1,
	generation bigint NOT NULL DEFAULT 0,
	last_seq bigint NOT NULL DEFAULT 0,
	active_request_id varchar(128),
	active_generation bigint,
	dsh_session_id varchar(64) NOT NULL DEFAULT '',
	created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
	CONSTRAINT ck_assistant_conversation_state CHECK (state IN ('idle', 'running', 'archived'))
);

CREATE INDEX IF NOT EXISTS idx_assistant_conversation_owner
	ON ptmj_assistant_conversation (user_id, state, updated_at DESC);

CREATE TABLE IF NOT EXISTS ptmj_assistant_request (
	conversation_id varchar(64) NOT NULL,
	request_id varchar(128) NOT NULL,
	user_id bigint NOT NULL,
	input_digest char(64) NOT NULL,
	generation bigint NOT NULL,
	accepted_version bigint NOT NULL DEFAULT 0,
	state varchar(16) NOT NULL DEFAULT 'accepted',
	created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (conversation_id, request_id),
	CONSTRAINT ck_assistant_request_state CHECK (state IN ('accepted', 'completed', 'failed', 'stopped'))
);

CREATE INDEX IF NOT EXISTS idx_assistant_request_owner
	ON ptmj_assistant_request (user_id, conversation_id);

CREATE TABLE IF NOT EXISTS ptmj_assistant_event (
	conversation_id varchar(64) NOT NULL,
	seq bigint NOT NULL,
	source_event_id varchar(128) NOT NULL,
	kind varchar(16) NOT NULL,
	payload text NOT NULL,
	generation bigint NOT NULL DEFAULT 0,
	created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (conversation_id, seq),
	CONSTRAINT uk_assistant_event_source UNIQUE (conversation_id, source_event_id),
	CONSTRAINT ck_assistant_event_kind CHECK (kind IN ('message', 'progress', 'turn'))
);

CREATE TABLE IF NOT EXISTS ptmj_assistant_model (
	user_id bigint PRIMARY KEY,
	base_url varchar(512) NOT NULL DEFAULT '',
	model varchar(128) NOT NULL DEFAULT '',
	api_key_ciphertext text,
	api_key_nonce varchar(64),
	remember boolean NOT NULL DEFAULT FALSE,
	major_preference varchar(80) NOT NULL DEFAULT '',
	grade_preference varchar(40) NOT NULL DEFAULT '',
	updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP
);`

// WorkspaceMigration only extends an existing assistant-owned table. It must
// run after SchemaSQL on databases created before workspace was introduced.
const WorkspaceMigration = `ALTER TABLE ptmj_assistant_conversation ADD COLUMN workspace varchar(80) NOT NULL DEFAULT 'global'`

// SchemaStatements splits SchemaSQL into executable statements. Splitting on
// ';' is safe because the DDL contains no semicolons inside literals.
func SchemaStatements() []string {
	raw := strings.Split(SchemaSQL, ";")
	statements := make([]string, 0, len(raw))
	for _, statement := range raw {
		if trimmed := strings.TrimSpace(statement); trimmed != "" {
			statements = append(statements, trimmed)
		}
	}
	return statements
}

// EnsureSchema applies the assistant DDL via the injected Connection.
// It returns an error on the first failing statement so startup fails fast.
func EnsureSchema(conn Connection) error {
	if conn == nil {
		return fmt.Errorf("assistant database connection is required")
	}
	for _, statement := range SchemaStatements() {
		if _, err := conn.Exec(statement); err != nil {
			return fmt.Errorf("initialize assistant schema: %w", err)
		}
	}
	return migrateWorkspace(conn)
}

func migrateWorkspace(conn Connection) error {
	const columnQuery = "SELECT workspace FROM ptmj_assistant_conversation LIMIT 0"
	if _, err := conn.Query(columnQuery); err == nil {
		return nil
	}
	if _, err := conn.Exec(WorkspaceMigration); err != nil {
		// Another initializer may have added the column concurrently. Only
		// suppress failure after verifying the real schema, never by error text.
		if _, probeErr := conn.Query(columnQuery); probeErr == nil {
			return nil
		}
		return fmt.Errorf("initialize assistant workspace: %w", err)
	}
	return nil
}
