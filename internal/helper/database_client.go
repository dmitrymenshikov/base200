package helper

import (
	"encoding/base64"
	"strings"
	"time"
)

// Database runs one of the fixed privileged database actions for the selected
// engine ("postgresql" or "mysql"). Callers never send SQL fragments. The
// optional privileges argument is one of store's access levels and is used
// only by the set_privileges action.
func (c *Client) Database(action, engine, name, user, password, database string, privileges ...string) (map[string]string, error) {
	params := map[string]string{
		"action": action, "engine": engine, "name": name, "user": user,
		"password": password, "database": database,
	}
	if len(privileges) > 0 {
		params["privileges"] = privileges[0]
	}
	resp, err := c.CallLong(OpDatabase, params, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// DatabaseDump creates a plain SQL dump under the backups directory.
func (c *Client) DatabaseDump(database, engine, path string) (string, error) {
	resp, err := c.CallLong(OpDatabase, map[string]string{
		"action": "dump", "engine": engine, "database": database, "path": path,
	}, 10*time.Minute)
	if err != nil {
		return "", err
	}
	return resp.Data["path"], nil
}

// DatabaseRestore restores a validated SQL dump into a database.
func (c *Client) DatabaseRestore(database, engine, path string) error {
	_, err := c.CallLong(OpDatabase, map[string]string{
		"action": "restore", "engine": engine, "database": database, "path": path,
	}, 10*time.Minute)
	return err
}

// Redis runs dbsize/bgsave/info on a logical database.
func (c *Client) Redis(action string, db int) (string, error) {
	resp, err := c.Call(OpDatabase, map[string]string{
		"action": "redis", "redis_action": action, "db": itoa(db),
	})
	if err != nil {
		return "", err
	}
	return resp.Data["output"], nil
}

// BasicAuthWrite replaces a whole htpasswd file with user:hash lines.
func (c *Client) BasicAuthWrite(path string, lines []string) error {
	_, err := c.Call(OpBasicAuthWrite, map[string]string{
		"path": path, "content_b64": base64.StdEncoding.EncodeToString([]byte(strings.Join(lines, "\n") + "\n")),
	})
	return err
}

// BasicAuthHash returns an APR1 hash suitable for an htpasswd file.
func (c *Client) BasicAuthHash(password string) (string, error) {
	resp, err := c.Call(OpBasicAuthHash, map[string]string{"password": password})
	if err != nil {
		return "", err
	}
	return resp.Data["hash"], nil
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
