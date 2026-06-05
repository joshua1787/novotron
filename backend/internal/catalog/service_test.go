package catalog

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	httplog "novotron/backend/internal/httpx/log"
)

type catalogFixture struct {
	OrgID         string
	OutletID      string
	OwnerUserID   string
	ManagerUserID string
	OtherOrgID    string
	OtherOutletID string
	OtherOwnerID  string
}

func TestCatalogCRUDSeedAndPriceAudit(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	adminConn := openCatalogAdminDB(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !catalogSchemaReady(t, ctx, adminConn) {
		t.Skip("catalog audit schema is not migrated")
	}

	fixture := seedCatalogFixture(t, ctx, adminConn)
	defer cleanupCatalogFixture(t, ctx, adminConn, fixture)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	tokenService := newCatalogTokenService(t)
	router := catalogTestRouter(database, tokenService)
	ownerToken := issueCatalogToken(t, tokenService, fixture.OrgID, fixture.OwnerUserID, auth.RoleOwner)
	managerToken := issueCatalogToken(t, tokenService, fixture.OrgID, fixture.ManagerUserID, auth.RoleManager)
	otherOwnerToken := issueCatalogToken(t, tokenService, fixture.OtherOrgID, fixture.OtherOwnerID, auth.RoleOwner)

	postCatalog(t, router, managerToken, "/v1/ingredients", http.StatusForbidden, map[string]any{
		"name": "Forbidden Flour",
		"unit": "kg",
	})

	ingredient := postCatalogJSON[Ingredient](t, router, ownerToken, "/v1/ingredients", http.StatusCreated, map[string]any{
		"name": "Milk",
		"unit": "ml",
	})
	if ingredient.ID == "" || ingredient.Name != "Milk" || ingredient.Unit != "ml" {
		t.Fatalf("created ingredient = %+v, want Milk/ml with ID", ingredient)
	}

	listIngredients := getCatalogJSON[ListIngredientsResponse](t, router, ownerToken, "/v1/ingredients?limit=10", http.StatusOK)
	if len(listIngredients.Ingredients) != 1 || listIngredients.Ingredients[0].ID != ingredient.ID {
		t.Fatalf("listed ingredients = %+v, want created ingredient", listIngredients.Ingredients)
	}

	updatedIngredient := patchCatalogJSON[Ingredient](t, router, ownerToken, "/v1/ingredients/"+ingredient.ID, http.StatusOK, map[string]any{
		"name": "Whole Milk",
	})
	if updatedIngredient.Name != "Whole Milk" || updatedIngredient.Unit != "ml" {
		t.Fatalf("updated ingredient = %+v, want Whole Milk/ml", updatedIngredient)
	}

	menuItem := postCatalogJSON[MenuItem](t, router, ownerToken, "/v1/menu-items", http.StatusCreated, map[string]any{
		"outlet_id":    fixture.OutletID,
		"name":         "Owner Special Coffee",
		"price_minor":  5000,
		"category":     "Beverages",
		"hsn_sac_code": "996331",
		"active":       true,
	})
	if menuItem.ID == "" || menuItem.OutletID == nil || *menuItem.OutletID != fixture.OutletID || !menuItem.Active {
		t.Fatalf("created menu item = %+v, want active item scoped to outlet", menuItem)
	}

	getCatalog(t, router, otherOwnerToken, "/v1/menu-items/"+menuItem.ID, http.StatusNotFound)

	requestID := "catalog-price-audit-test"
	req := catalogRequest(t, http.MethodPatch, "/v1/menu-items/"+menuItem.ID, ownerToken, map[string]any{
		"price_minor": 6500,
	})
	req.Header.Set(httplog.RequestIDHeader, requestID)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("price update status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var updatedItem MenuItem
	if err := json.NewDecoder(rec.Body).Decode(&updatedItem); err != nil {
		t.Fatalf("decode updated item: %v", err)
	}
	if updatedItem.PriceMinor != 6500 {
		t.Fatalf("updated price = %d, want 6500", updatedItem.PriceMinor)
	}
	assertPriceAuditEvent(t, ctx, adminConn, fixture, menuItem.ID, requestID)

	menuItems := getCatalogJSON[ListMenuItemsResponse](t, router, ownerToken, "/v1/menu-items?outlet_id="+fixture.OutletID+"&active=true", http.StatusOK)
	if len(menuItems.MenuItems) != 1 || menuItems.MenuItems[0].ID != menuItem.ID {
		t.Fatalf("listed menu items = %+v, want updated item", menuItems.MenuItems)
	}

	firstSeed := postCatalogJSON[SeedDemoMenuResponse](t, router, ownerToken, "/v1/menu-items/seed-demo", http.StatusCreated, map[string]any{
		"outlet_id": fixture.OutletID,
	})
	if firstSeed.Created != 15 || firstSeed.Existing != 0 || len(firstSeed.MenuItems) != 15 {
		t.Fatalf("first demo seed = created %d existing %d len %d, want 15/0/15", firstSeed.Created, firstSeed.Existing, len(firstSeed.MenuItems))
	}
	secondSeed := postCatalogJSON[SeedDemoMenuResponse](t, router, ownerToken, "/v1/menu-items/seed-demo", http.StatusCreated, map[string]any{
		"outlet_id": fixture.OutletID,
	})
	if secondSeed.Created != 0 || secondSeed.Existing != 15 || len(secondSeed.MenuItems) != 15 {
		t.Fatalf("second demo seed = created %d existing %d len %d, want 0/15/15", secondSeed.Created, secondSeed.Existing, len(secondSeed.MenuItems))
	}

	deleteCatalog(t, router, ownerToken, "/v1/menu-items/"+menuItem.ID, http.StatusNoContent)
	getCatalog(t, router, ownerToken, "/v1/menu-items/"+menuItem.ID, http.StatusNotFound)
	deleteCatalog(t, router, ownerToken, "/v1/ingredients/"+ingredient.ID, http.StatusNoContent)
	getCatalog(t, router, ownerToken, "/v1/ingredients/"+ingredient.ID, http.StatusNotFound)
}

func TestRecipeSetGetAndAllowsMissingRecipes(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	adminConn := openCatalogAdminDB(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !catalogSchemaReady(t, ctx, adminConn) {
		t.Skip("catalog recipe schema is not migrated")
	}

	fixture := seedCatalogFixture(t, ctx, adminConn)
	defer cleanupCatalogFixture(t, ctx, adminConn, fixture)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	tokenService := newCatalogTokenService(t)
	router := catalogTestRouter(database, tokenService)
	ownerToken := issueCatalogToken(t, tokenService, fixture.OrgID, fixture.OwnerUserID, auth.RoleOwner)
	otherOwnerToken := issueCatalogToken(t, tokenService, fixture.OtherOrgID, fixture.OtherOwnerID, auth.RoleOwner)

	milk := postCatalogJSON[Ingredient](t, router, ownerToken, "/v1/ingredients", http.StatusCreated, map[string]any{
		"name": "Milk",
		"unit": "ml",
	})
	coffee := postCatalogJSON[Ingredient](t, router, ownerToken, "/v1/ingredients", http.StatusCreated, map[string]any{
		"name": "Coffee Decoction",
		"unit": "ml",
	})
	otherOrgIngredient := postCatalogJSON[Ingredient](t, router, otherOwnerToken, "/v1/ingredients", http.StatusCreated, map[string]any{
		"name": "Other Org Milk",
		"unit": "ml",
	})

	menuItem := postCatalogJSON[MenuItem](t, router, ownerToken, "/v1/menu-items", http.StatusCreated, map[string]any{
		"outlet_id":    fixture.OutletID,
		"name":         "Recipe Filter Coffee",
		"price_minor":  5000,
		"category":     "Beverages",
		"hsn_sac_code": "996331",
	})
	noRecipeItem := postCatalogJSON[MenuItem](t, router, ownerToken, "/v1/menu-items", http.StatusCreated, map[string]any{
		"outlet_id":    fixture.OutletID,
		"name":         "Setup Later Item",
		"price_minor":  7000,
		"category":     "Beverages",
		"hsn_sac_code": "996331",
	})

	missingRecipe := getCatalogJSON[RecipeResponse](t, router, ownerToken, "/v1/menu-items/"+noRecipeItem.ID+"/recipe", http.StatusOK)
	if missingRecipe.MenuItem.ID != noRecipeItem.ID || len(missingRecipe.Ingredients) != 0 {
		t.Fatalf("missing recipe response = %+v, want item with no ingredients", missingRecipe)
	}

	recipe := putCatalogJSON[RecipeResponse](t, router, ownerToken, "/v1/menu-items/"+menuItem.ID+"/recipe", http.StatusOK, map[string]any{
		"ingredients": []map[string]any{
			{"ingredient_id": milk.ID, "qty_per_unit": "120.5000"},
			{"ingredient_id": coffee.ID, "qty_per_unit": 30},
		},
	})
	if recipe.MenuItem.ID != menuItem.ID || len(recipe.Ingredients) != 2 {
		t.Fatalf("recipe response = %+v, want two ingredients for menu item", recipe)
	}
	assertRecipeIngredient(t, recipe.Ingredients, milk.ID, "Milk", "ml", "120.5000")
	assertRecipeIngredient(t, recipe.Ingredients, coffee.ID, "Coffee Decoction", "ml", "30.0000")
	assertRecipeAuditEvent(t, ctx, adminConn, fixture, menuItem.ID, 0, 2)

	loaded := getCatalogJSON[RecipeResponse](t, router, ownerToken, "/v1/menu-items/"+menuItem.ID+"/recipe", http.StatusOK)
	if len(loaded.Ingredients) != 2 {
		t.Fatalf("loaded recipe ingredients = %d, want 2", len(loaded.Ingredients))
	}

	putCatalog(t, router, ownerToken, "/v1/menu-items/"+menuItem.ID+"/recipe", http.StatusBadRequest, map[string]any{
		"ingredients": []map[string]any{
			{"ingredient_id": milk.ID, "qty_per_unit": "1.0000"},
			{"ingredient_id": milk.ID, "qty_per_unit": "2.0000"},
		},
	})
	putCatalog(t, router, ownerToken, "/v1/menu-items/"+menuItem.ID+"/recipe", http.StatusBadRequest, map[string]any{
		"ingredients": []map[string]any{
			{"ingredient_id": milk.ID, "qty_per_unit": "0"},
		},
	})
	putCatalog(t, router, ownerToken, "/v1/menu-items/"+menuItem.ID+"/recipe", http.StatusNotFound, map[string]any{
		"ingredients": []map[string]any{
			{"ingredient_id": otherOrgIngredient.ID, "qty_per_unit": "1.0000"},
		},
	})
	afterFailedReplace := getCatalogJSON[RecipeResponse](t, router, ownerToken, "/v1/menu-items/"+menuItem.ID+"/recipe", http.StatusOK)
	if len(afterFailedReplace.Ingredients) != 2 {
		t.Fatalf("recipe after failed replace has %d ingredients, want original 2", len(afterFailedReplace.Ingredients))
	}

	cleared := putCatalogJSON[RecipeResponse](t, router, ownerToken, "/v1/menu-items/"+menuItem.ID+"/recipe", http.StatusOK, map[string]any{
		"ingredients": []map[string]any{},
	})
	if len(cleared.Ingredients) != 0 {
		t.Fatalf("cleared recipe ingredients = %+v, want empty", cleared.Ingredients)
	}
	assertRecipeAuditEvent(t, ctx, adminConn, fixture, menuItem.ID, 2, 0)

	getCatalog(t, router, otherOwnerToken, "/v1/menu-items/"+menuItem.ID+"/recipe", http.StatusNotFound)
}

func catalogTestRouter(database *db.DB, tokenService *auth.TokenService) http.Handler {
	router := chi.NewRouter()
	service := NewService(database)
	router.Group(func(r chi.Router) {
		r.Use(auth.AuthMiddleware(tokenService))
		r.Use(auth.RequireOwner)
		r.Get("/v1/ingredients", service.HandleListIngredients)
		r.Post("/v1/ingredients", service.HandleCreateIngredient)
		r.Get("/v1/ingredients/{id}", service.HandleGetIngredient)
		r.Patch("/v1/ingredients/{id}", service.HandleUpdateIngredient)
		r.Delete("/v1/ingredients/{id}", service.HandleDeleteIngredient)
		r.Get("/v1/menu-items", service.HandleListMenuItems)
		r.Post("/v1/menu-items", service.HandleCreateMenuItem)
		r.Post("/v1/menu-items/seed-demo", service.HandleSeedDemoMenu)
		r.Get("/v1/menu-items/{id}", service.HandleGetMenuItem)
		r.Patch("/v1/menu-items/{id}", service.HandleUpdateMenuItem)
		r.Delete("/v1/menu-items/{id}", service.HandleDeleteMenuItem)
		r.Get("/v1/menu-items/{id}/recipe", service.HandleGetRecipe)
		r.Put("/v1/menu-items/{id}/recipe", service.HandleSetRecipe)
	})

	return router
}

func postCatalogJSON[T any](t *testing.T, handler http.Handler, token string, path string, wantStatus int, payload map[string]any) T {
	t.Helper()

	rec := postCatalog(t, handler, token, path, wantStatus, payload)
	return decodeCatalogTestJSON[T](t, rec)
}

func patchCatalogJSON[T any](t *testing.T, handler http.Handler, token string, path string, wantStatus int, payload map[string]any) T {
	t.Helper()

	rec := patchCatalog(t, handler, token, path, wantStatus, payload)
	return decodeCatalogTestJSON[T](t, rec)
}

func putCatalogJSON[T any](t *testing.T, handler http.Handler, token string, path string, wantStatus int, payload map[string]any) T {
	t.Helper()

	rec := putCatalog(t, handler, token, path, wantStatus, payload)
	return decodeCatalogTestJSON[T](t, rec)
}

func getCatalogJSON[T any](t *testing.T, handler http.Handler, token string, path string, wantStatus int) T {
	t.Helper()

	rec := getCatalog(t, handler, token, path, wantStatus)
	return decodeCatalogTestJSON[T](t, rec)
}

func postCatalog(t *testing.T, handler http.Handler, token string, path string, wantStatus int, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()

	return doCatalog(t, handler, catalogRequest(t, http.MethodPost, path, token, payload), wantStatus)
}

func patchCatalog(t *testing.T, handler http.Handler, token string, path string, wantStatus int, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()

	return doCatalog(t, handler, catalogRequest(t, http.MethodPatch, path, token, payload), wantStatus)
}

func putCatalog(t *testing.T, handler http.Handler, token string, path string, wantStatus int, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()

	return doCatalog(t, handler, catalogRequest(t, http.MethodPut, path, token, payload), wantStatus)
}

func getCatalog(t *testing.T, handler http.Handler, token string, path string, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()

	return doCatalog(t, handler, catalogRequest(t, http.MethodGet, path, token, nil), wantStatus)
}

func deleteCatalog(t *testing.T, handler http.Handler, token string, path string, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()

	return doCatalog(t, handler, catalogRequest(t, http.MethodDelete, path, token, nil), wantStatus)
}

func catalogRequest(t *testing.T, method string, path string, token string, payload map[string]any) *http.Request {
	t.Helper()

	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			t.Fatalf("encode catalog request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &body)
	req.Header.Set("Authorization", "Bearer "+token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	return req
}

func doCatalog(t *testing.T, handler http.Handler, req *http.Request, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s %s status = %d, want %d; body=%s", req.Method, req.URL.String(), rec.Code, wantStatus, rec.Body.String())
	}

	return rec
}

func decodeCatalogTestJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()

	var response T
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode catalog response: %v", err)
	}

	return response
}

func openCatalogAdminDB(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()

	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		t.Skipf("admin database unavailable: %v", err)
	}

	return conn
}

func catalogSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.ingredients') IS NOT NULL
			AND to_regclass('public.menu_items') IS NOT NULL
			AND to_regclass('public.recipes') IS NOT NULL
			AND to_regclass('public.audit_events') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check catalog schema state: %v", err)
	}

	return migrated
}

func seedCatalogFixture(t *testing.T, ctx context.Context, conn *sql.DB) catalogFixture {
	t.Helper()

	fixture := catalogFixture{
		OrgID:         randomCatalogUUID(t),
		OutletID:      randomCatalogUUID(t),
		OwnerUserID:   randomCatalogUUID(t),
		ManagerUserID: randomCatalogUUID(t),
		OtherOrgID:    randomCatalogUUID(t),
		OtherOutletID: randomCatalogUUID(t),
		OtherOwnerID:  randomCatalogUUID(t),
	}

	execCatalogSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Catalog Test Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execCatalogSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Catalog Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execCatalogSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES ($1, $2, 'OWNER', $3, 'test-owner-hash', 'ACTIVE')
	`, fixture.OwnerUserID, fixture.OrgID, "owner-"+fixture.OwnerUserID+"@example.test")
	execCatalogSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES ($1, $2, 'MANAGER', $3, 'test-manager-hash', 'ACTIVE')
	`, fixture.ManagerUserID, fixture.OrgID, "manager-"+fixture.ManagerUserID+"@example.test")
	execCatalogSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Other Catalog Test Org', '29ABCDE1234F1Z6')
	`, fixture.OtherOrgID)
	execCatalogSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Other Catalog Outlet', 'Bengaluru', '29ABCDE1234F1Z6', 'KA')
	`, fixture.OtherOutletID, fixture.OtherOrgID)
	execCatalogSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES ($1, $2, 'OWNER', $3, 'test-other-owner-hash', 'ACTIVE')
	`, fixture.OtherOwnerID, fixture.OtherOrgID, "other-owner-"+fixture.OtherOwnerID+"@example.test")

	return fixture
}

func cleanupCatalogFixture(t *testing.T, ctx context.Context, conn *sql.DB, fixture catalogFixture) {
	t.Helper()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin catalog cleanup: %v", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, `SET LOCAL app.audit_maintenance = 'on'`); err != nil {
		t.Fatalf("enable catalog audit cleanup: %v", err)
	}

	orgIDs := []string{fixture.OrgID, fixture.OtherOrgID}
	for _, query := range []string{
		`DELETE FROM audit_events WHERE org_id = ANY($1)`,
		`DELETE FROM recipes WHERE org_id = ANY($1)`,
		`DELETE FROM menu_items WHERE org_id = ANY($1)`,
		`DELETE FROM ingredients WHERE org_id = ANY($1)`,
		`DELETE FROM users WHERE org_id = ANY($1)`,
		`DELETE FROM outlets WHERE org_id = ANY($1)`,
		`DELETE FROM organizations WHERE id = ANY($1)`,
	} {
		if _, err := tx.ExecContext(ctx, query, orgIDs); err != nil {
			t.Fatalf("execute catalog cleanup SQL: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit catalog cleanup: %v", err)
	}
}

func assertRecipeIngredient(t *testing.T, ingredients []RecipeIngredient, ingredientID string, name string, unit string, quantity string) {
	t.Helper()

	for _, ingredient := range ingredients {
		if ingredient.IngredientID == ingredientID {
			if ingredient.IngredientName != name || ingredient.Unit != unit || ingredient.QtyPerUnit != quantity {
				t.Fatalf("recipe ingredient = %+v, want %s/%s/%s", ingredient, name, unit, quantity)
			}
			return
		}
	}
	t.Fatalf("recipe ingredient %s not found in %+v", ingredientID, ingredients)
}

func assertPriceAuditEvent(t *testing.T, ctx context.Context, conn *sql.DB, fixture catalogFixture, menuItemID string, requestID string) {
	t.Helper()

	var beforePrice int64
	var afterPrice int64
	if err := conn.QueryRowContext(ctx, `
		SELECT (before->>'price_minor')::bigint, (after->>'price_minor')::bigint
		FROM audit_events
		WHERE org_id = $1
			AND actor_user_id = $2
			AND action = 'menu_item.price_changed'
			AND target_type = 'menu_item'
			AND target_id = $3
			AND request_id = $4
	`, fixture.OrgID, fixture.OwnerUserID, menuItemID, requestID).Scan(&beforePrice, &afterPrice); err != nil {
		t.Fatalf("load price audit event: %v", err)
	}
	if beforePrice != 5000 || afterPrice != 6500 {
		t.Fatalf("audit price transition = %d -> %d, want 5000 -> 6500", beforePrice, afterPrice)
	}
}

func assertRecipeAuditEvent(t *testing.T, ctx context.Context, conn *sql.DB, fixture catalogFixture, menuItemID string, beforeCount int, afterCount int) {
	t.Helper()

	var gotBefore int
	var gotAfter int
	if err := conn.QueryRowContext(ctx, `
		SELECT jsonb_array_length(before->'ingredients'), jsonb_array_length(after->'ingredients')
		FROM audit_events
		WHERE org_id = $1
			AND actor_user_id = $2
			AND action = 'menu_item.recipe_replaced'
			AND target_type = 'menu_item'
			AND target_id = $3
		ORDER BY created_at DESC
		LIMIT 1
	`, fixture.OrgID, fixture.OwnerUserID, menuItemID).Scan(&gotBefore, &gotAfter); err != nil {
		t.Fatalf("load recipe audit event: %v", err)
	}
	if gotBefore != beforeCount || gotAfter != afterCount {
		t.Fatalf("recipe audit ingredient counts = %d -> %d, want %d -> %d", gotBefore, gotAfter, beforeCount, afterCount)
	}
}

func newCatalogTokenService(t *testing.T) *auth.TokenService {
	t.Helper()

	service, err := auth.NewTokenService(strings.Repeat("c", 32))
	if err != nil {
		t.Fatalf("NewTokenService: %v", err)
	}

	return service
}

func issueCatalogToken(t *testing.T, service *auth.TokenService, orgID string, userID string, role string) string {
	t.Helper()

	token, err := service.IssueAccessToken(auth.Principal{
		UserID: userID,
		OrgID:  orgID,
		Role:   role,
	})
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	return token
}

func execCatalogSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute catalog SQL: %v", err)
	}
}

func randomCatalogUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("read random uuid bytes: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
