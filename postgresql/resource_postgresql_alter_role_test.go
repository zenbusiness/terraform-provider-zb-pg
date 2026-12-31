package postgresql

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/lib/pq"
)

func TestCreateAlterRoleQuery(t *testing.T) {
	cases := []struct {
		role, key, value string
		expected         string
	}{
		{"foo", "pgaudit.log", "none", `ALTER ROLE "foo" SET "pgaudit.log" TO 'none'`},
		{"sa@project.iam", "pgaudit.log", "read,write", `ALTER ROLE "sa@project.iam" SET "pgaudit.log" TO 'read,write'`},
		{`fo"o`, "application_name", `it's`, `ALTER ROLE "fo""o" SET "application_name" TO 'it''s'`},
	}

	for _, c := range cases {
		d := schema.TestResourceDataRaw(t, resourcePostgreSQLAlterRole().Schema, map[string]any{
			"role_name":       c.role,
			"parameter_key":   c.key,
			"parameter_value": c.value,
		})
		if out := createAlterRoleQuery(d); out != c.expected {
			t.Fatalf("error matching output and expected: %#v vs %#v", out, c.expected)
		}
	}
}

func TestCreateResetAlterRoleQuery(t *testing.T) {
	d := schema.TestResourceDataRaw(t, resourcePostgreSQLAlterRole().Schema, map[string]any{
		"role_name":     "foo",
		"parameter_key": "pgaudit.log",
	})

	expected := `ALTER ROLE "foo" RESET "pgaudit.log"`
	if out := createResetAlterRoleQuery(d); out != expected {
		t.Fatalf("error matching output and expected: %#v vs %#v", out, expected)
	}
}

func TestFindRoleParameter(t *testing.T) {
	config := []string{"pgaudit.log=read,write", "application_name=a=b", "DateStyle=ISO, DMY", "log_statement="}

	cases := []struct {
		key   string
		value string
		found bool
	}{
		{"pgaudit.log", "read,write", true},
		{"application_name", "a=b", true},
		{"datestyle", "ISO, DMY", true},
		{"log_statement", "", true},
		{"pgaudit", "", false},
		{"work_mem", "", false},
	}

	for _, c := range cases {
		value, found := findRoleParameter(config, c.key)
		if value != c.value || found != c.found {
			t.Fatalf("%s: got (%q, %t), want (%q, %t)", c.key, value, found, c.value, c.found)
		}
	}
}

// pgaudit is not installed on the test server, so pgaudit.log is a placeholder
// parameter there, which only a superuser may set.
func TestAccPostgresqlAlterRole(t *testing.T) {
	skipIfNotAcc(t)

	dsn := getTestConfigDSN(t)
	suffix, teardown := setupTestDatabase(t, false, true)
	defer teardown()
	_, roleName := getTestDBNames(suffix)

	config := func(auditValue string) string {
		return fmt.Sprintf(`
resource "postgresql_alter_role" "audit" {
  role_name       = %[1]q
  parameter_key   = "pgaudit.log"
  parameter_value = %[2]q
}

resource "postgresql_alter_role" "app_name" {
  role_name       = %[1]q
  parameter_key   = "application_name"
  parameter_value = "it's=here"
}
`, roleName, auditValue)
	}

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testSuperuserPreCheck(t)
		},
		Providers:    testAccProviders,
		CheckDestroy: checkRoleConfig(t, dsn, roleName),
		Steps: []resource.TestStep{
			{
				Config: config("none"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("postgresql_alter_role.audit", "parameter_value", "none"),
					resource.TestCheckResourceAttr("postgresql_alter_role.app_name", "parameter_value", "it's=here"),
					checkRoleConfig(t, dsn, roleName, "application_name=it's=here", "pgaudit.log=none"),
				),
			},
			{
				Config: config("read,write"),
				Check:  checkRoleConfig(t, dsn, roleName, "application_name=it's=here", "pgaudit.log=read,write"),
			},
			{
				// A parameter reset outside Terraform is set again.
				PreConfig: func() {
					dbExecute(t, dsn, fmt.Sprintf(`ALTER ROLE %s RESET "pgaudit.log"`, pq.QuoteIdentifier(roleName)))
				},
				Config: config("read,write"),
				Check:  checkRoleConfig(t, dsn, roleName, "application_name=it's=here", "pgaudit.log=read,write"),
			},
		},
	})
}

func getTestConfigDSN(t *testing.T) string {
	config := getTestConfig(t)
	return config.connStr("postgres")
}

func checkRoleConfig(t *testing.T, dsn, role string, expected ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			return err
		}
		defer closeDB(t, db)

		var config pq.StringArray
		if err := db.QueryRow("SELECT rolconfig FROM pg_roles WHERE rolname = $1", role).Scan(&config); err != nil {
			return fmt.Errorf("could not read the configuration of role %s: %w", role, err)
		}

		actual := slices.Sorted(slices.Values(config))
		if !slices.Equal(actual, expected) {
			return fmt.Errorf("role %s: got configuration %q, want %q", role, actual, expected)
		}
		return nil
	}
}
