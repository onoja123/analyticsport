package organizations

import (
	"fmt"

	"github.com/onoja123/analyticsport/internal/apperr"
)

type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
	RoleViewer Role = "viewer"
)

var rank = map[Role]int{
	RoleViewer: 1,
	RoleMember: 2,
	RoleAdmin:  3,
	RoleOwner:  4,
}

func ParseRole(raw string) (Role, error) {
	r := Role(raw)
	if _, ok := rank[r]; !ok {
		return "", apperr.Validation(fmt.Sprintf("Role must be one of owner, admin, member, viewer (got %q).", raw))
	}
	return r, nil
}

func (r Role) AtLeast(required Role) bool {
	return rank[r] >= rank[required]
}

type Permission string

const (
	PermViewAnalytics    Permission = "analytics:view"
	PermManageImports    Permission = "imports:manage"
	PermManageExports    Permission = "exports:manage"
	PermManageProjects   Permission = "projects:manage"
	PermManageProviders  Permission = "providers:manage"
	PermManageMigrations Permission = "migrations:manage"
	PermManageMembers    Permission = "members:manage"
	PermDeleteProject    Permission = "projects:delete"
	PermManageOrg        Permission = "organization:manage"
	PermViewAudit        Permission = "audit:view"
)

var required = map[Permission]Role{
	PermViewAnalytics:    RoleViewer,
	PermManageImports:    RoleMember,
	PermManageExports:    RoleMember,
	PermManageProjects:   RoleAdmin,
	PermManageProviders:  RoleAdmin,
	PermManageMigrations: RoleMember,
	PermManageMembers:    RoleAdmin,
	PermDeleteProject:    RoleAdmin,
	PermManageOrg:        RoleOwner,
	PermViewAudit:        RoleAdmin,
}

func (r Role) Can(p Permission) bool {
	min, ok := required[p]
	if !ok {
		return false
	}
	return r.AtLeast(min)
}

func Authorize(r Role, p Permission) error {
	if r.Can(p) {
		return nil
	}
	return apperr.Forbidden(fmt.Sprintf("Your role (%s) does not permit %s.", r, p))
}
