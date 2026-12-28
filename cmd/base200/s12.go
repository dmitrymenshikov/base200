package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"text/tabwriter"

	"github.com/dmitrymenshikov/base200/internal/api"
	"github.com/spf13/cobra"
)

// S12 adds database, token, Basic Auth and redirect management to the CLI.
// The Web UI uses the same endpoints; these commands are the scripting path
// and the emergency path when a browser is unavailable.

func dbCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "db",
		Short: "Manage databases and database users",
	}
	var engine string
	var ownerID int64
	create := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a PostgreSQL or MySQL database",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			db, err := c.CreateDatabase(args[0], engine, ownerID)
			if err != nil {
				return err
			}
			return emit(db, func() {
				fmt.Printf("Created database %s (id %d, engine %s)\n", db.Name, db.ID, db.Engine)
			})
		},
	}
	create.Flags().StringVar(&engine, "engine", "postgresql", "postgresql or mysql")
	create.Flags().Int64Var(&ownerID, "owner", 0, "owner user id")

	cmd.AddCommand(create, &cobra.Command{
		Use:   "list",
		Short: "List databases",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListDatabases()
			if err != nil {
				return err
			}
			return emit(list, func() {
				w := tabwriter.NewWriter(stdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "ID\tNAME\tENGINE\tOWNER\tSTATUS")
				for _, db := range list {
					fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%s\n", db.ID, db.Name, db.Engine, db.OwnerID, db.Status)
				}
				_ = w.Flush()
			})
		},
	})

	var username, password, privileges string
	var dbUserStdin bool
	userAdd := &cobra.Command{
		Use:   "user-add DATABASE_ID USERNAME",
		Short: "Create a database user (password via --password-stdin or DB_PASSWORD)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			pw, err := dbPasswordValue(password, dbUserStdin)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			u, err := c.CreateDBUser(id, username, pw, privileges)
			if err != nil {
				return err
			}
			return emit(u, func() {
				fmt.Printf("Created user %s for database %d (access: %s)\n", u.Username, id, u.Privileges)
				fmt.Printf("Password (shown once): %s\n", u.Password)
			})
		},
	}
	userAdd.Flags().StringVar(&username, "username", "", "database username")
	userAdd.Flags().StringVar(&password, "password", "", "database password (insecure; prefer --password-stdin or DB_PASSWORD)")
	userAdd.Flags().BoolVar(&dbUserStdin, "password-stdin", false, "read password from stdin")
	userAdd.Flags().StringVar(&privileges, "privileges", "all", "read, readwrite or all")
	_ = userAdd.MarkFlagRequired("username")

	var dbPwStdin bool
	userPassword := &cobra.Command{
		Use:   "user-password DATABASE_ID USERNAME",
		Short: "Change the password of a database user",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			pw, err := dbPasswordValue(password, dbPwStdin)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			u, err := c.UpdateDBUser(id, args[1], pw, "")
			if err != nil {
				return err
			}
			return emit(u, func() {
				fmt.Printf("Password updated for %s (shown once): %s\n", u.Username, u.Password)
			})
		},
	}
	userPassword.Flags().StringVar(&password, "password", "", "new database password (insecure; prefer --password-stdin or DB_PASSWORD)")
	userPassword.Flags().BoolVar(&dbPwStdin, "password-stdin", false, "read password from stdin")

	var accessLevel string
	userAccess := &cobra.Command{
		Use:   "user-access DATABASE_ID USERNAME",
		Short: "Change the access level of a database user",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			u, err := c.UpdateDBUser(id, args[1], "", accessLevel)
			if err != nil {
				return err
			}
			return emit(u, func() {
				fmt.Printf("Access for %s: %s\n", u.Username, u.Privileges)
			})
		},
	}
	userAccess.Flags().StringVar(&accessLevel, "privileges", "all", "read, readwrite or all")

	cmd.AddCommand(userAdd, userPassword, userAccess, &cobra.Command{
		Use:   "user-list DATABASE_ID",
		Short: "List users of a database",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListDBUsers(id)
			if err != nil {
				return err
			}
			return emit(list, func() {
				w := tabwriter.NewWriter(stdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "ID\tUSERNAME\tOWNER\tACCESS")
				for _, u := range list {
					fmt.Fprintf(w, "%d\t%s\t%d\t%s\n", u.ID, u.Username, u.OwnerID, u.Privileges)
				}
				_ = w.Flush()
			})
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "delete ID",
		Short: "Delete a database",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			return c.DeleteDatabase(id)
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "dump <name|id>",
		Short: "Write a SQL dump into /var/lib/base200/backups",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			id, name, err := findDatabase(c, args[0])
			if err != nil {
				return err
			}
			path, err := c.DumpDatabase(id)
			if err != nil {
				return err
			}
			return emit(map[string]string{"database": name, "path": path}, func() {
				fmt.Printf("Dump of %s written: %s\n", name, path)
			})
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "restore <name|id> <dump.sql>",
		Short: "Restore a SQL dump from /var/lib/base200/backups into a database",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			id, name, err := findDatabase(c, args[0])
			if err != nil {
				return err
			}
			path := args[1]
			if abs, err := filepath.Abs(path); err == nil {
				path = abs
			}
			if err := c.RestoreDatabase(id, path); err != nil {
				return err
			}
			return emit(map[string]string{"database": name, "path": path, "status": "restored"}, func() {
				fmt.Printf("Restored %s from %s\n", name, path)
			})
		},
	})
	return cmd
}

// findDatabase resolves a database by name or numeric id so both forms work.
func findDatabase(c *api.Client, ref string) (int64, string, error) {
	list, err := c.ListDatabases()
	if err != nil {
		return 0, "", err
	}
	for _, db := range list {
		if db.Name == ref {
			return db.ID, db.Name, nil
		}
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for _, db := range list {
			if db.ID == id {
				return db.ID, db.Name, nil
			}
		}
	}
	return 0, "", fmt.Errorf("database %q not found", ref)
}

func tokenCmd() *cobra.Command {
	var ttl int
	var name string
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Manage bearer tokens",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "list USER_ID",
		Short: "List user tokens",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.UserTokens(id)
			if err != nil {
				return err
			}
			return emit(list, func() {
				w := tabwriter.NewWriter(stdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "ID\tNAME\tEXPIRES")
				for _, tok := range list {
					fmt.Fprintf(w, "%d\t%s\t%s\n", tok.ID, tok.Name, tok.ExpiresAt)
				}
				_ = w.Flush()
			})
		},
	})
	issue := &cobra.Command{
		Use:   "issue USER_ID",
		Short: "Issue a token (plaintext shown once)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			plain, err := c.CreateUserToken(id, name, ttl)
			if err != nil {
				return err
			}
			fmt.Println(plain)
			return nil
		},
	}
	issue.Flags().StringVar(&name, "name", "cli", "token name")
	issue.Flags().IntVar(&ttl, "ttl", 0, "lifetime in hours (0 = server default)")
	cmd.AddCommand(issue)
	return cmd
}

func basicAuthCmd() *cobra.Command {
	var username, password string
	var fromStdin bool
	cmd := &cobra.Command{
		Use:   "basic-auth",
		Short: "Manage per-site Basic Auth users",
	}
	list := &cobra.Command{
		Use:   "list SITE_ID",
		Short: "List Basic Auth users",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.BasicAuthUsers(id)
			if err != nil {
				return err
			}
			return emit(list, func() {
				for _, u := range list {
					fmt.Println(u.Username)
				}
			})
		},
	}
	add := &cobra.Command{
		Use:   "add SITE_ID",
		Short: "Add a Basic Auth user",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			pw, err := cliPasswordValue(password, fromStdin)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			return c.CreateBasicAuthUser(id, username, pw)
		},
	}
	add.Flags().StringVar(&username, "user", "", "username")
	add.Flags().StringVar(&password, "password", "", "password (insecure; prefer --password-stdin)")
	add.Flags().BoolVar(&fromStdin, "password-stdin", false, "read password from stdin")
	_ = add.MarkFlagRequired("user")
	cmd.AddCommand(list, add)
	return cmd
}

func redirectCmd() *cobra.Command {
	var source, target string
	var code int
	cmd := &cobra.Command{
		Use:   "redirect",
		Short: "Manage site redirect rules",
	}
	list := &cobra.Command{
		Use:   "list SITE_ID",
		Short: "List redirects",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.Redirects(id)
			if err != nil {
				return err
			}
			return emit(list, func() {
				w := tabwriter.NewWriter(stdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "ID\tSOURCE\tTARGET\tCODE")
				for _, r := range list {
					fmt.Fprintf(w, "%d\t%s\t%s\t%d\n", r.ID, r.Source, r.Target, r.Code)
				}
				_ = w.Flush()
			})
		},
	}
	add := &cobra.Command{
		Use:   "add SITE_ID",
		Short: "Add a redirect",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			return c.CreateRedirect(id, source, target, code)
		},
	}
	add.Flags().StringVar(&source, "from", "", "source path (starts with /)")
	add.Flags().StringVar(&target, "to", "", "target URL")
	add.Flags().IntVar(&code, "code", 301, "301, 302, 307 or 308")
	_ = add.MarkFlagRequired("from")
	_ = add.MarkFlagRequired("to")
	cmd.AddCommand(list, add, &cobra.Command{
		Use:   "delete ID",
		Short: "Delete a redirect",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			return c.DeleteRedirect(id)
		},
	})
	return cmd
}

func stdout() *os.File { return os.Stdout }
