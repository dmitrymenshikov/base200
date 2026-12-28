package helper

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// restoreMu serializes database restores in one helper process. Temporary
// staging files are unique per call, but concurrent psql restores of the same
// database would still race with each other.
var restoreMu sync.Mutex

// opensslPasswdHash computes a crypt(3)-compatible hash with openssl. The
// password is fed on stdin instead of argv, where it would be visible to any
// local process through /proc.
func opensslPasswdHash(algorithm, password string) (string, error) {
	if strings.ContainsAny(password, "\x00\r\n") {
		return "", fmt.Errorf("password contains invalid characters")
	}
	salt := make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	cmd := exec.Command("/usr/bin/openssl", "passwd", algorithm,
		"-stdin", "-salt", hex.EncodeToString(salt))
	cmd.Stdin = strings.NewReader(password + "\n")
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("%s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", err
	}
	hash := strings.TrimSpace(string(out))
	if hash == "" {
		return "", fmt.Errorf("empty password hash")
	}
	return hash, nil
}

// stageRestoreDump creates a private 0700 directory and a 0600 staging file.
// The postgres user reads the SQL from the helper's stdin, so it never needs
// access to this directory, and the file is removed only by its owner.
func stageRestoreDump(data []byte) (string, func(), error) {
	dir, err := os.MkdirTemp("", "base200-restore-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	f, err := os.CreateTemp(dir, "dump-*.sql")
	if err != nil {
		cleanup()
		return "", nil, err
	}
	name := f.Name()
	cleanup = func() {
		_ = os.Remove(name)
		_ = os.Remove(dir)
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return name, cleanup, nil
}

// executeDatabase implements the fixed set of privileged database commands.
// Callers never supply SQL or shell fragments: only validated identifiers and
// a small action enum reach this function.
func (s *Server) executeDatabase(p map[string]string) Response {
	engine := p["engine"]
	if engine == "" {
		engine = "postgresql"
	}
	switch engine {
	case "postgresql":
		return s.executePostgresDatabase(p)
	case "mysql":
		return s.executeMySQLDatabase(p)
	default:
		return Response{OK: false, Error: "unsupported database engine: " + engine}
	}
}

// executePostgresDatabase implements the PostgreSQL/Redis subset.
func (s *Server) executePostgresDatabase(p map[string]string) Response {
	action := p["action"]
	name := p["name"]
	user := p["user"]
	password := p["password"]
	database := p["database"]

	switch action {
	case "create_db", "drop_db", "rename_db":
		if err := ValidateDBIdentifier(name); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		var args []string
		switch action {
		case "create_db":
			args = []string{"-u", "postgres", "--", "/usr/bin/createdb", "-E", "UTF8", name}
		case "drop_db":
			args = []string{"-u", "postgres", "--", "/usr/bin/dropdb", "--if-exists", name}
		case "rename_db":
			if err := ValidateDBIdentifier(database); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			args = []string{"-u", "postgres", "--", "/usr/bin/psql", "-v", "ON_ERROR_STOP=1",
				"-tAc", fmt.Sprintf("ALTER DATABASE %s RENAME TO %s", quoteIdent(database), quoteIdent(name))}
		}
		out, err := exec.Command("/usr/sbin/runuser", args...).CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"database": name}}

	case "create_user", "drop_user", "alter_password", "grant", "revoke", "set_privileges":
		if err := ValidateDBIdentifier(user); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		// Only GRANT-like actions need a database name. create_user is called
		// before the privileges step and legitimately has an empty one.
		if action == "grant" || action == "revoke" || action == "set_privileges" {
			if err := ValidateDBIdentifier(database); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
		}
		var sql string
		switch action {
		case "create_user":
			if err := ValidateDBPassword(password); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			sql = fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", quoteIdent(user), quoteLiteral(password))
		case "drop_user":
			sql = fmt.Sprintf("DROP ROLE IF EXISTS %s", quoteIdent(user))
			if database != "" {
				// Our GRANTs cover the database and the public schema, so a
				// plain DROP ROLE would fail with "some objects depend on it".
				if err := ValidateDBIdentifier(database); err != nil {
					return Response{OK: false, Error: err.Error()}
				}
				sql = fmt.Sprintf("REVOKE ALL PRIVILEGES ON DATABASE %s FROM %s; ", quoteIdent(database), quoteIdent(user))
				sql += fmt.Sprintf("REVOKE ALL PRIVILEGES ON SCHEMA public FROM %s; ", quoteIdent(user))
				sql += fmt.Sprintf("REVOKE ALL ON ALL TABLES IN SCHEMA public FROM %s; ", quoteIdent(user))
				sql += fmt.Sprintf("REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM %s; ", quoteIdent(user))
				sql += fmt.Sprintf("DROP ROLE IF EXISTS %s", quoteIdent(user))
			}
		case "alter_password":
			if err := ValidateDBPassword(password); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			sql = fmt.Sprintf("ALTER ROLE %s PASSWORD '%s'", quoteIdent(user), quoteLiteral(password))
		case "grant":
			sql = fmt.Sprintf("GRANT ALL PRIVILEGES ON DATABASE %s TO %s", quoteIdent(database), quoteIdent(user))
		case "revoke":
			sql = fmt.Sprintf("REVOKE ALL PRIVILEGES ON DATABASE %s FROM %s", quoteIdent(database), quoteIdent(user))
		case "set_privileges":
			var privErr error
			sql, privErr = postgresPrivilegeSQL(p["privileges"], database, user)
			if privErr != nil {
				return Response{OK: false, Error: privErr.Error()}
			}
		}
		// CREATE ROLE/ALTER ROLE embed the password. Pass the SQL on stdin so
		// it cannot leak through argv, /proc or the process table.
		cmd := exec.Command("/usr/sbin/runuser", "-u", "postgres", "--",
			"/usr/bin/psql", "-v", "ON_ERROR_STOP=1", "-q")
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"user": user}}

	case "dump":
		if err := ValidateDBIdentifier(database); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		path := p["path"]
		if err := ValidateDBDumpPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command("/usr/sbin/runuser", "-u", "postgres", "--",
			"/usr/bin/pg_dump", "--no-owner", "--no-privileges", database).Output()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(err.Error()))}
		}
		if err := os.WriteFile(path, out, 0o640); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"path": path, "size": strconv.Itoa(len(out))}}

	case "size":
		// Read-only size query. The identifier is validated above and the SQL
		// text is fixed: no caller-controlled SQL reaches the database.
		if err := ValidateDBIdentifier(database); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command("/usr/sbin/runuser", "-u", "postgres", "--",
			"/usr/bin/psql", "-tAc", "SELECT pg_database_size('"+database+"')").Output()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(err.Error()))}
		}
		return Response{OK: true, Data: map[string]string{"bytes": strings.TrimSpace(string(out))}}

	case "restore":
		if err := ValidateDBIdentifier(database); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		path := p["path"]
		if err := ValidateDBDumpPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		restoreMu.Lock()
		defer restoreMu.Unlock()
		data, err := os.ReadFile(path)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		staged, cleanup, err := stageRestoreDump(data)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		defer cleanup()
		input, err := os.Open(staged)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		defer input.Close()
		// psql reads the dump from stdin, so the postgres user never needs
		// to traverse the private staging directory.
		cmd := exec.Command("/usr/sbin/runuser", "-u", "postgres", "--",
			"/usr/bin/psql", "-v", "ON_ERROR_STOP=1", "-d", database)
		cmd.Stdin = input
		out, err := cmd.CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"database": database}}

	case "redis":
		redisAction := p["redis_action"]
		dbIndex := p["db"]
		n, err := strconv.Atoi(dbIndex)
		if err != nil || n < 0 || n > 15 {
			return Response{OK: false, Error: "redis database must be 0..15"}
		}
		var args []string
		switch redisAction {
		case "dbsize":
			args = []string{"-n", dbIndex, "DBSIZE"}
		case "bgsave":
			args = []string{"BGSAVE"}
		case "info":
			args = []string{"-n", dbIndex, "INFO", "keyspace"}
		default:
			return Response{OK: false, Error: "invalid redis action"}
		}
		out, err := exec.Command("/usr/bin/redis-cli", args...).CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}

	default:
		return Response{OK: false, Error: "invalid database action"}
	}
}

// executeMySQLDatabase implements the same action enum for MySQL. Root uses
// socket authentication (auth_socket), so no password ever reaches the CLI.
func (s *Server) executeMySQLDatabase(p map[string]string) Response {
	action := p["action"]
	name := p["name"]
	user := p["user"]
	password := p["password"]
	database := p["database"]

	const mysqlBin = "/usr/bin/mysql"
	const dumpBin = "/usr/bin/mysqldump"
	for _, bin := range []string{mysqlBin, dumpBin} {
		if _, err := os.Stat(bin); err != nil {
			return Response{OK: false, Error: "MySQL client is not installed; install the mysql-client package first"}
		}
	}
	run := func(sql string) Response {
		// Password-bearing CREATE USER/ALTER USER statements must not be
		// visible in argv; mysql accepts SQL on stdin instead.
		cmd := exec.Command(mysqlBin, "-u", "root")
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true}
	}

	switch action {
	case "create_db", "drop_db":
		if err := ValidateDBIdentifier(name); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if action == "create_db" {
			return run("CREATE DATABASE IF NOT EXISTS " + quoteMySQLIdent(name) + " CHARACTER SET utf8mb4")
		}
		return run("DROP DATABASE IF EXISTS " + quoteMySQLIdent(name))

	case "rename_db":
		// MySQL has no atomic database rename. Refuse instead of silently
		// producing an incomplete or destructive copy.
		return Response{OK: false, Error: "переименование MySQL-БД не поддерживается; создайте новую БД"}

	case "create_user", "drop_user", "alter_password", "grant", "revoke", "set_privileges":
		if err := ValidateDBIdentifier(user); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		account := "'" + quoteMySQLLiteral(user) + "'@'localhost'"
		switch action {
		case "create_user":
			if err := ValidateDBPassword(password); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			return run("CREATE USER IF NOT EXISTS " + account + " IDENTIFIED BY '" + quoteMySQLLiteral(password) + "'")
		case "drop_user":
			return run("DROP USER IF EXISTS " + account)
		case "alter_password":
			if err := ValidateDBPassword(password); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			return run("ALTER USER " + account + " IDENTIFIED BY '" + quoteMySQLLiteral(password) + "'")
		case "grant", "revoke", "set_privileges":
			if err := ValidateDBIdentifier(database); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			if action == "set_privileges" {
				level := p["privileges"]
				if !validPrivilegeLevel(level) {
					return Response{OK: false, Error: "неизвестный уровень доступа"}
				}
				// MySQL refuses REVOKE when the user has no grant on this
				// database yet (ERROR 1141). That is the normal state for a
				// freshly created user, so ignore only this error and grant
				// the requested level.
				revoke := run("REVOKE ALL PRIVILEGES ON " + quoteMySQLIdent(database) + ".* FROM " + account)
				if !revoke.OK && !strings.Contains(revoke.Error, "There is no such grant") {
					return revoke
				}
				return run("GRANT " + mysqlPrivileges(level) + " ON " + quoteMySQLIdent(database) + ".* TO " + account)
			}
			priv := "GRANT ALL PRIVILEGES ON "
			if action == "revoke" {
				priv = "REVOKE ALL PRIVILEGES ON "
			}
			sql := priv + quoteMySQLIdent(database) + ".* "
			if action == "revoke" {
				sql += "FROM " + account
			} else {
				sql += "TO " + account
			}
			return run(sql)
		}

	case "dump":
		if err := ValidateDBIdentifier(database); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		path := p["path"]
		if err := ValidateDBDumpPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command(dumpBin, "--no-tablespaces", "--single-transaction", database).Output()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		if err := os.WriteFile(path, out, 0o640); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"path": path, "size": strconv.Itoa(len(out))}}

	case "size":
		// Fixed aggregate query; only a validated identifier is interpolated.
		if err := ValidateDBIdentifier(database); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		sql := "SELECT COALESCE(SUM(data_length + index_length), 0) FROM information_schema.tables WHERE table_schema = '" + quoteMySQLLiteral(database) + "'"
		out, err := exec.Command(mysqlBin, "-u", "root", "-N", "-B", "-e", sql).Output()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(err.Error()))}
		}
		return Response{OK: true, Data: map[string]string{"bytes": strings.TrimSpace(string(out))}}

	case "restore":
		if err := ValidateDBIdentifier(database); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		path := p["path"]
		if err := ValidateDBDumpPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		cmd := exec.Command(mysqlBin, "-u", "root", database)
		cmd.Stdin = bytes.NewReader(data)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"database": database}}
	}

	return Response{OK: false, Error: "invalid database action"}
}

func quoteMySQLIdent(v string) string { return "`" + strings.ReplaceAll(v, "`", "``") + "`" }

func quoteMySQLLiteral(v string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(v)
}

// validPrivilegeLevel accepts only the three levels exposed by the panel.
func validPrivilegeLevel(level string) bool {
	switch level {
	case "read", "readwrite", "all":
		return true
	}
	return false
}

func mysqlPrivileges(level string) string {
	switch level {
	case "read":
		return "SELECT"
	case "readwrite":
		return "SELECT, INSERT, UPDATE, DELETE"
	default:
		return "ALL PRIVILEGES"
	}
}

// postgresPrivilegeSQL builds a fixed, fully quoted set of statements for one
// access level. The caller supplies only validated identifiers and an enum.
func postgresPrivilegeSQL(level, database, user string) (string, error) {
	if !validPrivilegeLevel(level) {
		return "", fmt.Errorf("неизвестный уровень доступа")
	}
	db, u := quoteIdent(database), quoteIdent(user)
	base := fmt.Sprintf("REVOKE ALL PRIVILEGES ON DATABASE %s FROM %s; ", db, u)
	base += fmt.Sprintf("GRANT CONNECT ON DATABASE %s TO %s; ", db, u)
	base += fmt.Sprintf("GRANT USAGE ON SCHEMA public TO %s; ", u)
	switch level {
	case "read":
		base += fmt.Sprintf("GRANT SELECT ON ALL TABLES IN SCHEMA public TO %s", u)
	case "readwrite":
		base += fmt.Sprintf("GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO %s; ", u)
		base += fmt.Sprintf("GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO %s", u)
	default:
		base += fmt.Sprintf("GRANT ALL PRIVILEGES ON ALL TABLES IN SCHEMA public TO %s; ", u)
		base += fmt.Sprintf("GRANT ALL PRIVILEGES ON ALL SEQUENCES IN SCHEMA public TO %s", u)
	}
	return base, nil
}

func quoteIdent(v string) string { return `"` + strings.ReplaceAll(v, `"`, `""`) + `"` }

func quoteLiteral(v string) string { return strings.ReplaceAll(v, `'`, `''`) }

// executeBasicAuthWrite replaces a whole htpasswd file from validated
// user:APR1-hash lines stored by the API.
func (s *Server) executeBasicAuthWrite(p map[string]string) Response {
	path := p["path"]
	if err := ValidateBasicAuthPath(path); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	content, err := base64.StdEncoding.DecodeString(p["content_b64"])
	if err != nil || len(content) > 1<<16 {
		return Response{OK: false, Error: "invalid htpasswd content"}
	}
	for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 || parts[0] == "" || strings.ContainsAny(parts[0], "\r\n:") ||
			!strings.HasPrefix(parts[1], "$apr1$") || len(parts[1]) > 128 {
			return Response{OK: false, Error: "invalid htpasswd entry"}
		}
	}
	if err := writeHtpasswd(path, content); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true, Data: map[string]string{"path": path}}
}

// executeBasicAuthHash returns an APR1 hash suitable for an htpasswd file.
func (s *Server) executeBasicAuthHash(p map[string]string) Response {
	password := p["password"]
	if len(password) < 6 || len(password) > 256 || strings.ContainsAny(password, "\x00\r\n") {
		return Response{OK: false, Error: "invalid password"}
	}
	hash, err := opensslPasswdHash("-apr1", password)
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true, Data: map[string]string{"hash": hash}}
}
