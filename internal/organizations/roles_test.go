package organizations

import "testing"

func TestPermissionMatrix(t *testing.T) {
	permissions := []Permission{
		PermViewAnalytics, PermManageImports, PermManageExports, PermManageProjects,
		PermManageProviders, PermManageMigrations, PermManageMembers, PermDeleteProject,
		PermManageOrg, PermViewAudit,
	}

	matrix := map[Role][]bool{
		RoleViewer: {true, false, false, false, false, false, false, false, false, false},
		RoleMember: {true, true, true, false, false, true, false, false, false, false},
		RoleAdmin:  {true, true, true, true, true, true, true, true, false, true},
		RoleOwner:  {true, true, true, true, true, true, true, true, true, true},
	}

	for role, expected := range matrix {
		for i, permission := range permissions {
			got := role.Can(permission)
			if got != expected[i] {
				t.Errorf("%s.Can(%s) = %v, want %v", role, permission, got, expected[i])
			}

			err := Authorize(role, permission)
			if (err == nil) != expected[i] {
				t.Errorf("Authorize(%s, %s) error = %v, want allowed = %v", role, permission, err, expected[i])
			}
		}
	}
}

func TestUnknownRoleHasNoPermissions(t *testing.T) {
	unknown := Role("superuser")
	for _, permission := range []Permission{PermViewAnalytics, PermManageOrg} {
		if unknown.Can(permission) {
			t.Errorf("an unknown role was granted %s", permission)
		}
	}
}

func TestUnknownPermissionIsDenied(t *testing.T) {
	if RoleOwner.Can(Permission("everything")) {
		t.Fatal("an unregistered permission was granted to the owner")
	}
}

func TestRoleAtLeast(t *testing.T) {
	tests := []struct {
		role     Role
		required Role
		want     bool
	}{
		{RoleOwner, RoleViewer, true},
		{RoleOwner, RoleOwner, true},
		{RoleAdmin, RoleOwner, false},
		{RoleMember, RoleAdmin, false},
		{RoleMember, RoleMember, true},
		{RoleViewer, RoleMember, false},
	}

	for _, tc := range tests {
		if got := tc.role.AtLeast(tc.required); got != tc.want {
			t.Errorf("%s.AtLeast(%s) = %v, want %v", tc.role, tc.required, got, tc.want)
		}
	}
}

func TestParseRole(t *testing.T) {
	for _, valid := range []string{"owner", "admin", "member", "viewer"} {
		if _, err := ParseRole(valid); err != nil {
			t.Errorf("ParseRole(%q): %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "Owner", "superuser", "root"} {
		if _, err := ParseRole(invalid); err == nil {
			t.Errorf("ParseRole(%q) unexpectedly succeeded", invalid)
		}
	}
}

func TestSlugify(t *testing.T) {
	tests := []struct{ input, want string }{
		{"Onoja Labs", "onoja-labs"},
		{"  Spaced   Out  ", "spaced-out"},
		{"UPPER", "upper"},
		{"with_underscores", "with-underscores"},
		{"punctuation!!!here", "punctuation-here"},
		{"--leading-and-trailing--", "leading-and-trailing"},
		{"already-slugged", "already-slugged"},
		{"123", "123"},
		{"", ""},
	}

	for _, tc := range tests {
		if got := Slugify(tc.input); got != tc.want {
			t.Errorf("Slugify(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestValidateSlug(t *testing.T) {
	tests := []struct {
		slug    string
		wantErr bool
	}{
		{"onoja-labs", false},
		{"a1", false},
		{"a", true},
		{"", true},
		{"Onoja", true},
		{"has space", true},
		{"trailing-", true},
		{"-leading", true},
		{"double--hyphen", true},
		{"under_score", true},
		{"api", true},
		{"admin", true},
	}

	for _, tc := range tests {
		err := ValidateSlug(tc.slug)
		if (err != nil) != tc.wantErr {
			t.Errorf("ValidateSlug(%q) error = %v, want error = %v", tc.slug, err, tc.wantErr)
		}
	}
}
