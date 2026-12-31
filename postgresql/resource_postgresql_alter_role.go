package postgresql

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/lib/pq"
)

const (
	alterRoleNameAttr  = "role_name"
	alterRoleKeyAttr   = "parameter_key"
	alterRoleValueAttr = "parameter_value"
)

// resourcePostgreSQLAlterRole manages one configuration parameter of an
// existing role, with ALTER ROLE ... SET.
func resourcePostgreSQLAlterRole() *schema.Resource {
	return &schema.Resource{
		Create: PGResourceFunc(resourcePostgreSQLAlterRoleCreate),
		Read:   PGResourceFunc(resourcePostgreSQLAlterRoleRead),
		Delete: PGResourceFunc(resourcePostgreSQLAlterRoleDelete),

		Schema: map[string]*schema.Schema{
			alterRoleNameAttr: {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The name of an existing role",
			},
			alterRoleKeyAttr: {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The configuration parameter to set on the role. List parameters such as search_path are not supported",
			},
			alterRoleValueAttr: {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The value of the configuration parameter",
			},
		},
	}
}

func resourcePostgreSQLAlterRoleCreate(db *DBConnection, d *schema.ResourceData) error {
	if err := execOnLockedRole(db, d, createAlterRoleQuery(d)); err != nil {
		return err
	}

	d.SetId(generateAlterRoleID(d))

	return resourcePostgreSQLAlterRoleRead(db, d)
}

func resourcePostgreSQLAlterRoleRead(db *DBConnection, d *schema.ResourceData) error {
	role := d.Get(alterRoleNameAttr).(string)
	key := d.Get(alterRoleKeyAttr).(string)

	var config pq.StringArray
	err := db.QueryRow("SELECT rolconfig FROM pg_catalog.pg_roles WHERE rolname = $1", role).Scan(&config)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		log.Printf("[WARN] PostgreSQL role (%q) not found", role)
		d.SetId("")
		return nil
	case err != nil:
		return fmt.Errorf("error reading the configuration of role %s: %w", role, err)
	}

	value, found := findRoleParameter(config, key)
	if !found {
		log.Printf("[WARN] PostgreSQL role (%q) has no %q parameter", role, key)
		d.SetId("")
		return nil
	}

	if err := d.Set(alterRoleValueAttr, value); err != nil {
		return err
	}
	d.SetId(generateAlterRoleID(d))

	return nil
}

func resourcePostgreSQLAlterRoleDelete(db *DBConnection, d *schema.ResourceData) error {
	return execOnLockedRole(db, d, createResetAlterRoleQuery(d))
}

// execOnLockedRole serialises changes to a role. Concurrent ALTER ROLE
// statements on the same role fail with "tuple concurrently updated".
func execOnLockedRole(db *DBConnection, d *schema.ResourceData, query string) error {
	txn, err := startTransaction(db.client, "")
	if err != nil {
		return err
	}
	defer deferredRollback(txn)

	if err := pgLockRole(txn, d.Get(alterRoleNameAttr).(string)); err != nil {
		return err
	}

	if _, err := txn.Exec(query); err != nil {
		return fmt.Errorf("could not execute %q: %w", query, err)
	}

	if err := txn.Commit(); err != nil {
		return fmt.Errorf("could not commit transaction: %w", err)
	}

	return nil
}

func createAlterRoleQuery(d *schema.ResourceData) string {
	return fmt.Sprintf(
		"ALTER ROLE %s SET %s TO '%s'",
		pq.QuoteIdentifier(d.Get(alterRoleNameAttr).(string)),
		pq.QuoteIdentifier(d.Get(alterRoleKeyAttr).(string)),
		pqQuoteLiteral(d.Get(alterRoleValueAttr).(string)),
	)
}

func createResetAlterRoleQuery(d *schema.ResourceData) string {
	return fmt.Sprintf(
		"ALTER ROLE %s RESET %s",
		pq.QuoteIdentifier(d.Get(alterRoleNameAttr).(string)),
		pq.QuoteIdentifier(d.Get(alterRoleKeyAttr).(string)),
	)
}

// findRoleParameter looks up a parameter in the "name=value" entries of
// pg_roles.rolconfig.
func findRoleParameter(config []string, key string) (string, bool) {
	for _, entry := range config {
		name, value, found := strings.Cut(entry, "=")
		// PostgreSQL parameter names are case insensitive.
		if found && strings.EqualFold(name, key) {
			return value, true
		}
	}
	return "", false
}

func generateAlterRoleID(d *schema.ResourceData) string {
	return strings.Join([]string{
		d.Get(alterRoleNameAttr).(string),
		d.Get(alterRoleKeyAttr).(string),
		d.Get(alterRoleValueAttr).(string),
	}, "_")
}
