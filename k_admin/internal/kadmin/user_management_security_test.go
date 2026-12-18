package kadmin

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/GoAdminGroup/go-admin/modules/db"
	"github.com/GoAdminGroup/go-admin/plugins/admin/models"
	"github.com/gin-gonic/gin"
)

type fakeManagedRole struct {
	ID            int64
	Name          string
	Slug          string
	PermissionIDs []int64
	MenuURIs      []string
}

type fakeManagedUser struct {
	ID            int64
	Username      string
	Name          string
	Password      string
	Avatar        string
	Status        string
	RoleIDs       []int64
	PermissionIDs []int64
}

type fakeManagedPermission struct {
	ID         int64
	Slug       string
	HTTPMethod string
	HTTPPath   string
}

type fakeManagedResult struct{ rows int64 }

func (r fakeManagedResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeManagedResult) RowsAffected() (int64, error) { return r.rows, nil }

type fakeManagedDB struct {
	db.Connection
	nextUserID  int64
	users       map[int64]*fakeManagedUser
	roles       map[int64]*fakeManagedRole
	permissions map[int64]*fakeManagedPermission
}

func newFakeManagedDB() *fakeManagedDB {
	return &fakeManagedDB{
		nextUserID:  100,
		users:       make(map[int64]*fakeManagedUser),
		roles:       make(map[int64]*fakeManagedRole),
		permissions: make(map[int64]*fakeManagedPermission),
	}
}

func (f *fakeManagedDB) Name() string            { return "postgresql" }
func (f *fakeManagedDB) GetDelimiter() string    { return `"` }
func (f *fakeManagedDB) GetDelimiter2() string   { return `"` }
func (f *fakeManagedDB) GetDelimiters() []string { return []string{`"`, `"`} }

func (f *fakeManagedDB) QueryWithConnection(_ string, query string, args ...interface{}) ([]map[string]interface{}, error) {
	return f.Query(query, args...)
}
func (f *fakeManagedDB) QueryWithTx(_ *sql.Tx, query string, args ...interface{}) ([]map[string]interface{}, error) {
	return f.Query(query, args...)
}
func (f *fakeManagedDB) QueryWith(_ *sql.Tx, _ string, query string, args ...interface{}) ([]map[string]interface{}, error) {
	return f.Query(query, args...)
}
func (f *fakeManagedDB) ExecWithConnection(_ string, query string, args ...interface{}) (sql.Result, error) {
	return f.Exec(query, args...)
}
func (f *fakeManagedDB) ExecWithTx(_ *sql.Tx, query string, args ...interface{}) (sql.Result, error) {
	return f.Exec(query, args...)
}
func (f *fakeManagedDB) ExecWith(_ *sql.Tx, _ string, query string, args ...interface{}) (sql.Result, error) {
	return f.Exec(query, args...)
}

func fakeManagedResultValue(rows int64) fakeManagedResult { return fakeManagedResult{rows: rows} }

func (f *fakeManagedDB) Query(query string, args ...interface{}) ([]map[string]interface{}, error) {
	trimmed := strings.TrimSpace(query)
	lower := strings.ToLower(trimmed)

	if strings.Contains(lower, "information_schema.columns") {
		return []map[string]interface{}{{"column_name": "id"}}, nil
	}

	// go-admin orm insert -> postgres RETURNING id
	if strings.HasPrefix(lower, "insert into") && (strings.Contains(lower, `"goadmin_users"`) || strings.Contains(lower, "`goadmin_users`")) {
		columns := parseInsertColumns(trimmed)
		values := make(map[string]interface{})
		for i, column := range columns {
			if i < len(args) {
				values[column] = args[i]
			}
		}
		f.nextUserID++
		id := f.nextUserID
		user := &fakeManagedUser{
			ID:       id,
			Username: toString(values["username"]),
			Name:     toString(values["name"]),
			Password: toString(values["password"]),
			Avatar:   toString(values["avatar"]),
			Status:   toString(values["status"]),
		}
		if user.Status == "" {
			user.Status = "enable"
		}
		f.users[id] = user
		return []map[string]interface{}{{"id": id}}, nil
	}

	if strings.HasPrefix(lower, "select") {
		switch {
		case strings.Contains(trimmed, "FROM goadmin_role_permissions") || strings.Contains(lower, "from goadmin_role_permissions"):
			roleID := toInt64(args[0])
			role := f.roles[roleID]
			if role == nil {
				return nil, nil
			}
			rows := make([]map[string]interface{}, 0, len(role.PermissionIDs))
			for _, permissionID := range role.PermissionIDs {
				if permission, ok := f.permissions[permissionID]; ok {
					rows = append(rows, map[string]interface{}{
						"slug": permission.Slug, "http_method": permission.HTTPMethod, "http_path": permission.HTTPPath,
					})
				}
			}
			return rows, nil
		case strings.Contains(trimmed, "FROM goadmin_user_permissions") || strings.Contains(lower, "from goadmin_user_permissions"):
			userID := toInt64(args[0])
			user := f.users[userID]
			if user == nil {
				return nil, nil
			}
			rows := make([]map[string]interface{}, 0, len(user.PermissionIDs))
			for _, permissionID := range user.PermissionIDs {
				if permission, ok := f.permissions[permissionID]; ok {
					rows = append(rows, map[string]interface{}{
						"slug": permission.Slug, "http_method": permission.HTTPMethod, "http_path": permission.HTTPPath,
					})
				}
			}
			return rows, nil
		case strings.Contains(trimmed, "FROM goadmin_role_users") && strings.Contains(trimmed, "goadmin_roles"):
			userID := toInt64(args[0])
			user := f.users[userID]
			if user == nil {
				return nil, nil
			}
			rows := make([]map[string]interface{}, 0, len(user.RoleIDs))
			for _, roleID := range user.RoleIDs {
				name, slug := "", ""
				if role, ok := f.roles[roleID]; ok {
					name, slug = role.Name, role.Slug
				}
				rows = append(rows, map[string]interface{}{"role_id": roleID, "name": name, "slug": slug})
			}
			return rows, nil
		case strings.Contains(trimmed, "FROM goadmin_roles WHERE id = ?"):
			role := f.roles[toInt64(args[0])]
			if role == nil {
				return nil, nil
			}
			return []map[string]interface{}{{"id": role.ID, "name": role.Name, "slug": role.Slug}}, nil
		case strings.Contains(trimmed, "FROM goadmin_permissions WHERE slug = ?"):
			return []map[string]interface{}{{"id": int64(1)}}, nil
		case strings.Contains(trimmed, "FROM goadmin_menu WHERE uri = ?"):
			return []map[string]interface{}{{"id": int64(10)}}, nil
		case strings.Contains(trimmed, "FROM goadmin_users WHERE id = ?"):
			user := f.users[toInt64(args[0])]
			if user == nil {
				return nil, nil
			}
			return []map[string]interface{}{{"id": user.ID, "username": user.Username}}, nil
		case strings.Contains(trimmed, "SELECT username FROM goadmin_users WHERE id = ?"):
			user := f.users[toInt64(args[0])]
			if user == nil {
				return nil, nil
			}
			return []map[string]interface{}{{"username": user.Username}}, nil
		case strings.Contains(trimmed, "SELECT id, username FROM goadmin_users"):
			rows := make([]map[string]interface{}, 0, len(f.users))
			for _, user := range f.users {
				rows = append(rows, map[string]interface{}{"id": user.ID, "username": user.Username})
			}
			return rows, nil
		case strings.Contains(lower, `select * from "goadmin_users"`):
			rows := make([]map[string]interface{}, 0, len(f.users))
			for _, user := range f.users {
				rows = append(rows, map[string]interface{}{
					"id": user.ID, "username": user.Username, "name": user.Name, "password": user.Password,
					"avatar": user.Avatar, "status": user.Status,
					"created_at": "2026-01-02 03:04:05", "updated_at": "2026-01-02 03:04:05",
				})
			}
			return rows, nil
		case strings.Contains(lower, `from "goadmin_role_users"`) && strings.Contains(lower, `goadmin_roles`):
			rows := make([]map[string]interface{}, 0)
			for _, user := range f.users {
				for _, roleID := range user.RoleIDs {
					name := ""
					if role, ok := f.roles[roleID]; ok {
						name = role.Name
					}
					rows = append(rows, map[string]interface{}{
						"user_id": user.ID, "role_id": roleID, "name": name,
					})
				}
			}
			return rows, nil
		case strings.Contains(lower, `from "goadmin_department_roles"`):
			return nil, nil
		case strings.Contains(lower, `from "goadmin_role_menu"`) && strings.Contains(lower, `goadmin_menu`):
			rows := make([]map[string]interface{}, 0)
			for _, roleIDValue := range args {
				roleID := toInt64(roleIDValue)
				if role, ok := f.roles[roleID]; ok {
					for _, uri := range role.MenuURIs {
						rows = append(rows, map[string]interface{}{"uri": uri})
					}
				}
			}
			return rows, nil
		case strings.Contains(lower, `from "goadmin_permissions"`) && (strings.Contains(lower, `http_path" like`) || strings.Contains(lower, "http_path like")):
			prefix := strings.TrimSuffix(toString(args[0]), "%")
			rows := make([]map[string]interface{}, 0)
			for _, permission := range f.permissions {
				if strings.HasPrefix(permission.HTTPPath, prefix) {
					rows = append(rows, map[string]interface{}{
						"slug": permission.Slug, "http_method": permission.HTTPMethod, "http_path": permission.HTTPPath,
					})
				}
			}
			return rows, nil
		}
	}
	return nil, errors.New("fakeManagedDB: unsupported query: " + query)
}

func (f *fakeManagedDB) Exec(query string, args ...interface{}) (sql.Result, error) {
	trimmed := strings.TrimSpace(query)
	lower := strings.ToLower(trimmed)

	if strings.HasPrefix(lower, "insert into") && strings.Contains(lower, "goadmin_role_users") {
		roleID := toInt64(args[0])
		userID := toInt64(args[1])
		if user := f.users[userID]; user != nil {
			found := false
			for _, existing := range user.RoleIDs {
				if existing == roleID {
					found = true
					break
				}
			}
			if !found {
				user.RoleIDs = append(user.RoleIDs, roleID)
			}
		}
		return fakeManagedResultValue(1), nil
	}
	if strings.HasPrefix(lower, "update") && strings.Contains(lower, `"goadmin_users"`) {
		columns := parseUpdateColumns(trimmed)
		values := make(map[string]interface{})
		for i, column := range columns {
			if i < len(args) {
				values[column] = args[i]
			}
		}
		userID := toInt64(args[len(args)-1])
		user := f.users[userID]
		if user == nil {
			return fakeManagedResultValue(0), nil
		}
		if name, ok := values["username"]; ok {
			user.Username = toString(name)
		}
		if name, ok := values["name"]; ok {
			user.Name = toString(name)
		}
		if avatar, ok := values["avatar"]; ok {
			user.Avatar = toString(avatar)
		}
		if status, ok := values["status"]; ok {
			user.Status = toString(status)
		}
		if password, ok := values["password"]; ok {
			user.Password = toString(password)
		}
		return fakeManagedResultValue(1), nil
	}
	if strings.HasPrefix(lower, "delete from") {
		userID := toInt64(args[0])
		switch {
		case strings.Contains(lower, "goadmin_role_users"):
			if user := f.users[userID]; user != nil {
				user.RoleIDs = nil
			}
			return fakeManagedResultValue(1), nil
		case strings.Contains(lower, "goadmin_user_permissions"):
			if user := f.users[userID]; user != nil {
				user.PermissionIDs = nil
			}
			return fakeManagedResultValue(1), nil
		case strings.Contains(lower, "goadmin_users"):
			if _, ok := f.users[userID]; !ok {
				return fakeManagedResultValue(0), nil
			}
			delete(f.users, userID)
			return fakeManagedResultValue(1), nil
		}
	}
	if strings.HasPrefix(lower, "insert into") && strings.Contains(lower, "kadmin_notifications") {
		return nil, errors.New("notification store unused in security tests")
	}
	return fakeManagedResultValue(0), nil
}

func parseInsertColumns(query string) []string {
	start := strings.Index(query, "(")
	end := strings.Index(query, ")")
	if start < 0 || end <= start {
		return nil
	}
	raw := query[start+1 : end]
	columns := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		columns = append(columns, strings.Trim(strings.TrimSpace(part), "`\""))
	}
	return columns
}

func parseUpdateColumns(query string) []string {
	lower := strings.ToLower(query)
	setIndex := strings.Index(lower, " set ")
	whereIndex := strings.Index(lower, " where ")
	if setIndex < 0 {
		return nil
	}
	end := len(query)
	if whereIndex > setIndex {
		end = whereIndex
	}
	raw := query[setIndex+5 : end]
	columns := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		eq := strings.Index(part, "=")
		if eq < 0 {
			continue
		}
		columns = append(columns, strings.Trim(strings.TrimSpace(part[:eq]), "`\""))
	}
	return columns
}

func (f *fakeManagedDB) addRole(role fakeManagedRole) {
	copyRole := role
	f.roles[role.ID] = &copyRole
}

func (f *fakeManagedDB) addPermission(permission fakeManagedPermission) {
	copyPermission := permission
	f.permissions[permission.ID] = &copyPermission
}

func (f *fakeManagedDB) addUser(user fakeManagedUser) {
	copyUser := user
	f.users[user.ID] = &copyUser
}

func (f *fakeManagedDB) actorModel(userID int64) models.UserModel {
	user := f.users[userID]
	if user == nil {
		return models.UserModel{}
	}
	model := models.UserModel{Id: user.ID, UserName: user.Username, Name: user.Name, Password: user.Password}
	for _, roleID := range user.RoleIDs {
		role, ok := f.roles[roleID]
		if !ok {
			continue
		}
		model.Roles = append(model.Roles, models.RoleModel{Id: role.ID, Name: role.Name, Slug: role.Slug})
		for _, permissionID := range role.PermissionIDs {
			if permission, ok := f.permissions[permissionID]; ok {
				model.Permissions = append(model.Permissions, models.PermissionModel{
					Id: permission.ID, Slug: permission.Slug,
					HttpMethod: []string{permission.HTTPMethod},
					HttpPath:   []string{permission.HTTPPath},
				})
			}
		}
	}
	for _, permissionID := range user.PermissionIDs {
		if permission, ok := f.permissions[permissionID]; ok {
			model.Permissions = append(model.Permissions, models.PermissionModel{
				Id: permission.ID, Slug: permission.Slug,
				HttpMethod: []string{permission.HTTPMethod},
				HttpPath:   []string{permission.HTTPPath},
			})
		}
	}
	return model
}

func securityFixture() (*fakeManagedDB, *fakeManagedPermission, *fakeManagedPermission, *fakeManagedPermission, *fakeManagedPermission) {
	fake := newFakeManagedDB()
	pUserManage := fakeManagedPermission{ID: 1, Slug: userManagePermission, HTTPMethod: "GET", HTTPPath: "/api/users"}
	pCreate := fakeManagedPermission{ID: 2, Slug: userCreatePermission, HTTPMethod: "POST", HTTPPath: "/api/users"}
	pUpdate := fakeManagedPermission{ID: 3, Slug: userUpdatePermission, HTTPMethod: "PUT", HTTPPath: "/api/users/{id}"}
	pStatus := fakeManagedPermission{ID: 4, Slug: userStatusPermission, HTTPMethod: "PUT", HTTPPath: "/api/users/{id}/status"}
	pDelete := fakeManagedPermission{ID: 5, Slug: userDeletePermission, HTTPMethod: "DELETE", HTTPPath: "/api/users/{id}"}
	pPassword := fakeManagedPermission{ID: 6, Slug: userPasswordPermission, HTTPMethod: "PUT", HTTPPath: "/api/users/{id}/password"}
	pImport := fakeManagedPermission{ID: 7, Slug: userImportPermission, HTTPMethod: "POST", HTTPPath: "/api/users/import"}
	pWildcard := fakeManagedPermission{ID: 8, Slug: "*", HTTPMethod: "", HTTPPath: "*"}
	pViewer := fakeManagedPermission{ID: 9, Slug: "system:viewer:view", HTTPMethod: "GET", HTTPPath: "/api/viewer"}
	pElevated := fakeManagedPermission{ID: 10, Slug: userDeletePermission, HTTPMethod: "DELETE", HTTPPath: "/api/users/{id}"}
	pTrailingWildcard := fakeManagedPermission{ID: 11, Slug: "system:platform_user:list", HTTPMethod: "GET", HTTPPath: "/api/platform-users*"}
	for _, permission := range []fakeManagedPermission{
		pUserManage, pCreate, pUpdate, pStatus, pDelete, pPassword, pImport,
		pWildcard, pViewer, pElevated, pTrailingWildcard,
	} {
		fake.addPermission(permission)
	}

	fake.addRole(fakeManagedRole{ID: 1, Name: "Administrator", Slug: "administrator", PermissionIDs: []int64{8}})
	fake.addRole(fakeManagedRole{ID: 2, Name: "Operator", Slug: "operator", PermissionIDs: []int64{1, 2, 3, 4, 6, 7, 9}})
	fake.addRole(fakeManagedRole{ID: 3, Name: "Administrator", Slug: "custom-admin", PermissionIDs: []int64{1}})
	fake.addRole(fakeManagedRole{ID: 4, Name: "WildcardRole", Slug: "wildcard-role", PermissionIDs: []int64{8}})
	fake.addRole(fakeManagedRole{ID: 5, Name: "Viewer", Slug: "viewer", PermissionIDs: []int64{9}})
	fake.addRole(fakeManagedRole{ID: 6, Name: "Elevated", Slug: "elevated", PermissionIDs: []int64{1, 5}})

	fake.addUser(fakeManagedUser{ID: 1, Username: "admin", Name: "Administrator", Status: "enable", RoleIDs: []int64{1}, PermissionIDs: []int64{8}})
	fake.addUser(fakeManagedUser{ID: 2, Username: "operator", Name: "Operator", Status: "enable", RoleIDs: []int64{2}})
	fake.addUser(fakeManagedUser{ID: 3, Username: "user-three", Name: "User Three", Status: "enable", RoleIDs: []int64{5}})
	fake.addUser(fakeManagedUser{ID: 4, Username: "admin-clone", Name: "Admin Clone", Status: "enable", RoleIDs: []int64{1}})
	fake.addUser(fakeManagedUser{ID: 5, Username: "named-admin", Name: "Named Admin", Status: "enable", RoleIDs: []int64{3}})
	fake.addUser(fakeManagedUser{ID: 6, Username: "wild-admin", Name: "Wild Admin", Status: "enable", RoleIDs: []int64{4}})
	fake.addUser(fakeManagedUser{ID: 7, Username: "张三", Name: "历史中文用户", Status: "enable", RoleIDs: []int64{5}})
	return fake, &pUserManage, &pCreate, &pUpdate, &pPassword
}

func securityEngine(store *Store, actor models.UserModel) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api")
	api.Use(func(c *gin.Context) {
		c.Set("vben_user", actor)
		c.Set("vben_user_id", actor.Id)
		c.Next()
	})
	api.POST("/users", store.createManagedUser)
	api.POST("/users/import", store.importManagedUsers)
	api.PUT("/users/:id", store.updateManagedUser)
	api.PUT("/users/:id/status", store.updateManagedUserStatus)
	api.DELETE("/users/:id", store.deleteManagedUser)
	api.PUT("/users/:id/password", store.resetManagedUserPassword)
	return engine
}

func securityRequest(t *testing.T, engine *gin.Engine, method, path string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func TestAdminUsernameVariantsNeverGetPrivilege(t *testing.T) {
	for _, username := range []string{"admin", "Admin", "AdMiN", "ADMIN"} {
		user := models.UserModel{Id: 9, UserName: username}
		if userModelIsSuperAdmin(user) {
			t.Fatalf("username %q must not be treated as super admin without roles/permissions", username)
		}
	}
	if !userModelIsSuperAdmin(models.UserModel{Roles: []models.RoleModel{{Id: 1, Name: "Super Admin", Slug: "super-admin"}}}) {
		t.Fatal("role id 1 must be treated as administrator")
	}
	if !userModelIsSuperAdmin(models.UserModel{Roles: []models.RoleModel{{Id: 9, Name: "Administrator"}}}) {
		t.Fatal("role named Administrator must be treated as administrator")
	}
	if !userModelIsSuperAdmin(models.UserModel{Permissions: []models.PermissionModel{{Slug: "*"}}}) {
		t.Fatal("wildcard permission must be treated as super admin")
	}
}

func TestCreateManagedUserRejectsAdminAndOutOfBoundsRoles(t *testing.T) {
	fake, _, _, _, _ := securityFixture()
	store := &Store{conn: fake}
	actor := fake.actorModel(2)
	if userModelIsSuperAdmin(actor) {
		t.Fatal("operator actor must not be super admin")
	}
	engine := securityEngine(store, actor)

	for _, roleIDs := range [][]int64{{1}, {3}, {4}, {6}} {
		recorder := securityRequest(t, engine, http.MethodPost, "/api/users", map[string]interface{}{
			"username": "new-admin-" + strings.Join(roleIDsString(roleIDs), "-"),
			"password": "Pass1234",
			"roleIds":  roleIDs,
		})
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("roleIds=%v status=%d body=%s, want 403", roleIDs, recorder.Code, recorder.Body.String())
		}
	}
	if len(fake.users) != 7 {
		t.Fatalf("forbidden role assignments must not insert users, got %d users", len(fake.users))
	}

	// 可在自身权限边界内授予 Viewer 角色，并正常创建账号。
	recorder := securityRequest(t, engine, http.MethodPost, "/api/users", map[string]interface{}{
		"username": "allowed-user",
		"password": "Pass1234",
		"roleIds":  []int64{5},
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("allowed create status=%d body=%s", recorder.Code, recorder.Body.String())
	}

	// 禁止中文用户名与大小写不敏感重名。
	for _, username := range []string{"张三", "OPERATOR"} {
		recorder = securityRequest(t, engine, http.MethodPost, "/api/users", map[string]interface{}{
			"username": username,
			"password": "Pass1234",
			"roleIds":  []int64{5},
		})
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("username %q status=%d body=%s, want 400", username, recorder.Code, recorder.Body.String())
		}
	}
}

func roleIDsString(roleIDs []int64) []string {
	res := make([]string, 0, len(roleIDs))
	for _, roleID := range roleIDs {
		res = append(res, strconv.FormatInt(roleID, 10))
	}
	return res
}

func formatID(id int64) string {
	return strconv.FormatInt(id, 10)
}

func TestUpdateManagedUserRejectsSelfAndOtherEscalation(t *testing.T) {
	fake, _, _, _, _ := securityFixture()
	store := &Store{conn: fake}
	actor := fake.actorModel(2)
	engine := securityEngine(store, actor)

	// B 链：非超级管理员更新自己并把 roleIds 改成 [1] / 越权角色。
	for _, roleIDs := range [][]int64{{1}, {3}, {4}, {6}} {
		recorder := securityRequest(t, engine, http.MethodPut, "/api/users/2", map[string]interface{}{
			"username": "operator",
			"roleIds":  roleIDs,
		})
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("self roleIds=%v status=%d body=%s, want 403", roleIDs, recorder.Code, recorder.Body.String())
		}
	}
	if fake.users[2].RoleIDs[0] != 2 || len(fake.users[2].RoleIDs) != 1 {
		t.Fatalf("self roles changed after denied escalation: %v", fake.users[2].RoleIDs)
	}

	// 更新其它低权限用户时也不能授予高权限角色。
	for _, roleIDs := range [][]int64{{1}, {3}, {4}, {6}} {
		recorder := securityRequest(t, engine, http.MethodPut, "/api/users/3", map[string]interface{}{
			"username": "user-three",
			"roleIds":  roleIDs,
		})
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("other roleIds=%v status=%d body=%s, want 403", roleIDs, recorder.Code, recorder.Body.String())
		}
	}

	// 同一角色集合允许编辑自身其它字段。
	recorder := securityRequest(t, engine, http.MethodPut, "/api/users/2", map[string]interface{}{
		"username": "operator",
		"name":     "Operator Renamed",
		"roleIds":  []int64{2},
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("same-role self update status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestResetPasswordRejectsProtectedTargetsForNonSuperAdmin(t *testing.T) {
	fake, _, _, _, _ := securityFixture()
	store := &Store{conn: fake}
	actor := fake.actorModel(2)
	engine := securityEngine(store, actor)

	// C 链：非超级管理员不能重置 id==1 或任何 Administrator/`*` 账号密码。
	for _, targetID := range []int64{1, 4, 5, 6} {
		recorder := securityRequest(t, engine, http.MethodPut, "/api/users/"+formatID(targetID)+"/password", map[string]string{
			"password": "Takeover123",
		})
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("reset protected target %d status=%d body=%s, want 403", targetID, recorder.Code, recorder.Body.String())
		}
	}
	if fake.users[1].Password != "" {
		t.Fatal("protected account password was modified")
	}

	// 普通账号仍可被重置。
	recorder := securityRequest(t, engine, http.MethodPut, "/api/users/3/password", map[string]string{
		"password": "NewPass123",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("reset ordinary target status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if fake.users[3].Password == "" {
		t.Fatal("ordinary password was not written")
	}
}

func TestProtectedTargetProtectionExtendsBeyondID1(t *testing.T) {
	fake, _, _, _, _ := securityFixture()
	store := &Store{conn: fake}
	operator := fake.actorModel(2)
	engine := securityEngine(store, operator)

	for _, targetID := range []int64{4, 5, 6} {
		for _, testCase := range []struct {
			method string
			path   string
			body   interface{}
		}{
			{http.MethodPut, "/api/users/" + formatID(targetID), map[string]interface{}{"username": "rename-admin", "roleIds": []int64{5}}},
			{http.MethodPut, "/api/users/" + formatID(targetID) + "/status", map[string]string{"status": "disable"}},
			{http.MethodDelete, "/api/users/" + formatID(targetID), nil},
			{http.MethodPut, "/api/users/" + formatID(targetID) + "/password", map[string]string{"password": "Takeover123"}},
		} {
			recorder := securityRequest(t, engine, testCase.method, testCase.path, testCase.body)
			if recorder.Code != http.StatusForbidden {
				t.Fatalf("%s %s status=%d body=%s, want 403", testCase.method, testCase.path, recorder.Code, recorder.Body.String())
			}
		}
	}
	if _, ok := fake.users[4]; !ok {
		t.Fatal("protected account was deleted")
	}

	// 超级管理员可以管理/重置 Administrator 目标，但仍不能被禁用/删除。
	super := fake.actorModel(1)
	superEngine := securityEngine(store, super)
	recorder := securityRequest(t, superEngine, http.MethodPut, "/api/users/4/password", map[string]string{
		"password": "SuperReset123",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("super reset protected target status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	recorder = securityRequest(t, superEngine, http.MethodPut, "/api/users/4/status", map[string]string{"status": "disable"})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("super disable protected target status=%d body=%s, want 400", recorder.Code, recorder.Body.String())
	}
	recorder = securityRequest(t, superEngine, http.MethodDelete, "/api/users/4", nil)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("super delete protected target status=%d body=%s, want 400", recorder.Code, recorder.Body.String())
	}

	// 超级管理员编辑受保护账号时强制保持启用且不替换其角色。
	recorder = securityRequest(t, superEngine, http.MethodPut, "/api/users/4", map[string]interface{}{
		"username": "admin-clone",
		"name":     "Admin Clone Updated",
		"status":   "disable",
		"roleIds":  []int64{5},
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("super update protected target status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if fake.users[4].Status != "enable" || len(fake.users[4].RoleIDs) != 1 || fake.users[4].RoleIDs[0] != 1 {
		t.Fatalf("protected target status/roles changed: status=%q roles=%v", fake.users[4].Status, fake.users[4].RoleIDs)
	}
}

func TestManagedUserChineseAndCaseDuplicatePolicyKeepsHistory(t *testing.T) {
	fake, _, _, _, _ := securityFixture()
	store := &Store{conn: fake}
	operator := fake.actorModel(2)
	engine := securityEngine(store, operator)

	// 历史中文用户名保留，仅编辑其它字段允许。
	recorder := securityRequest(t, engine, http.MethodPut, "/api/users/7", map[string]interface{}{
		"username": "张三",
		"name":     "更新中文用户",
		"roleIds":  []int64{5},
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("edit historical Chinese user status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if fake.users[7].Username != "张三" {
		t.Fatalf("historical Chinese username changed: %q", fake.users[7].Username)
	}

	// 改名为新的中文名必须拒绝。
	recorder = securityRequest(t, engine, http.MethodPut, "/api/users/7", map[string]interface{}{
		"username": "李四",
		"roleIds":  []int64{5},
	})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("rename to new Chinese name status=%d body=%s, want 400", recorder.Code, recorder.Body.String())
	}

	// 历史大小写变体重名拒绝新建/改名（例如 admin 已存在时 AdMiN）。
	recorder = securityRequest(t, engine, http.MethodPut, "/api/users/3", map[string]interface{}{
		"username": "AdMiN",
		"roleIds":  []int64{5},
	})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("rename to case duplicate status=%d body=%s, want 400", recorder.Code, recorder.Body.String())
	}

	// 导入拒绝中文用户名与大小写重名。
	csvChinese := "username,password,name,status,role_ids\n张三,Pass1234,张三,enable,5\n"
	recorder = securityRequest(t, engine, http.MethodPost, "/api/users/import", map[string]string{
		"format": "csv", "content": csvChinese,
	})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("import Chinese username status=%d body=%s, want 400", recorder.Code, recorder.Body.String())
	}
	csvDuplicate := "username,password,name,status,role_ids\nOPERATOR,Pass1234,dup,enable,5\n"
	recorder = securityRequest(t, engine, http.MethodPost, "/api/users/import", map[string]string{
		"format": "csv", "content": csvDuplicate,
	})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("import case duplicate status=%d body=%s, want 400", recorder.Code, recorder.Body.String())
	}
}
