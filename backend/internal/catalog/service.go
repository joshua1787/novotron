// Package catalog owns menu, ingredient, and recipe setup workflows.
package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"novotron/backend/internal/audit"
	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	httplog "novotron/backend/internal/httpx/log"
)

const (
	priceChangeAuditAction   = "menu_item.price_changed"
	recipeReplaceAuditAction = "menu_item.recipe_replaced"
	defaultCatalogLimit      = 200
	maxCatalogLimit          = 500
)

var (
	// ErrNotFound means the catalog entity is absent or hidden by tenant RLS.
	ErrNotFound = errors.New("catalog record not found")
	// ErrInvalidRequest means the request cannot be safely applied.
	ErrInvalidRequest = errors.New("invalid catalog request")
)

// Service owns catalog setup APIs.
type Service struct {
	database *db.DB
}

// NewService creates a catalog service backed by the application database role.
func NewService(database *db.DB) *Service {
	return &Service{database: database}
}

// Ingredient is one stock ingredient.
type Ingredient struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Unit      string    `json:"unit"`
	CreatedAt time.Time `json:"created_at"`
}

// MenuItem is one sellable menu item.
type MenuItem struct {
	ID         string    `json:"id"`
	OutletID   *string   `json:"outlet_id,omitempty"`
	Name       string    `json:"name"`
	PriceMinor int64     `json:"price_minor"`
	Category   string    `json:"category"`
	HSNSACCode string    `json:"hsn_sac_code"`
	Active     bool      `json:"active"`
	CreatedAt  time.Time `json:"created_at"`
}

// RecipeIngredient is one ingredient quantity used by a menu item recipe.
type RecipeIngredient struct {
	ID             string    `json:"id"`
	IngredientID   string    `json:"ingredient_id"`
	IngredientName string    `json:"ingredient_name"`
	Unit           string    `json:"unit"`
	QtyPerUnit     string    `json:"qty_per_unit"`
	CreatedAt      time.Time `json:"created_at"`
}

// ListIngredientsResponse is returned by GET /v1/ingredients.
type ListIngredientsResponse struct {
	Ingredients []Ingredient `json:"ingredients"`
	Limit       int          `json:"limit"`
}

// ListMenuItemsResponse is returned by GET /v1/menu-items.
type ListMenuItemsResponse struct {
	MenuItems []MenuItem `json:"menu_items"`
	Limit     int        `json:"limit"`
}

// SeedDemoMenuResponse is returned by POST /v1/menu-items/seed-demo.
type SeedDemoMenuResponse struct {
	MenuItems []MenuItem `json:"menu_items"`
	Created   int        `json:"created"`
	Existing  int        `json:"existing"`
}

// RecipeResponse is returned by recipe set/get endpoints.
type RecipeResponse struct {
	MenuItem    MenuItem           `json:"menu_item"`
	Ingredients []RecipeIngredient `json:"ingredients"`
}

type createIngredientRequest struct {
	Name string `json:"name"`
	Unit string `json:"unit"`
}

type updateIngredientRequest struct {
	Name *string `json:"name"`
	Unit *string `json:"unit"`
}

type createMenuItemRequest struct {
	OutletID   *string `json:"outlet_id"`
	Name       string  `json:"name"`
	PriceMinor int64   `json:"price_minor"`
	Category   string  `json:"category"`
	HSNSACCode string  `json:"hsn_sac_code"`
	Active     *bool   `json:"active"`
}

type updateMenuItemRequest struct {
	OutletID   *string `json:"outlet_id"`
	Name       *string `json:"name"`
	PriceMinor *int64  `json:"price_minor"`
	Category   *string `json:"category"`
	HSNSACCode *string `json:"hsn_sac_code"`
	Active     *bool   `json:"active"`
}

type seedDemoMenuRequest struct {
	OutletID string `json:"outlet_id"`
}

type setRecipeRequest struct {
	Ingredients []recipeIngredientRequest `json:"ingredients"`
}

type recipeIngredientRequest struct {
	IngredientID string         `json:"ingredient_id"`
	QtyPerUnit   recipeQuantity `json:"qty_per_unit"`
}

type recipeQuantity string

type listIngredientsRequest struct {
	Limit int
}

type listMenuItemsRequest struct {
	OutletID string
	Active   *bool
	Limit    int
}

// HandleListIngredients processes GET /v1/ingredients.
func (s *Service) HandleListIngredients(w http.ResponseWriter, r *http.Request) {
	request, err := parseListIngredientsRequest(r)
	if err != nil {
		writeCatalogError(w, http.StatusBadRequest, err.Error())
		return
	}
	response, err := s.ListIngredients(r.Context(), request)
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusOK, response)
}

// HandleCreateIngredient processes POST /v1/ingredients.
func (s *Service) HandleCreateIngredient(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeCatalogError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request createIngredientRequest
	if err := decodeCatalogJSON(r, &request); err != nil {
		writeCatalogError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ingredient, err := s.CreateIngredient(r.Context(), principal, request)
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusCreated, ingredient)
}

// HandleGetIngredient processes GET /v1/ingredients/{id}.
func (s *Service) HandleGetIngredient(w http.ResponseWriter, r *http.Request) {
	ingredient, err := s.GetIngredient(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusOK, ingredient)
}

// HandleUpdateIngredient processes PATCH /v1/ingredients/{id}.
func (s *Service) HandleUpdateIngredient(w http.ResponseWriter, r *http.Request) {
	var request updateIngredientRequest
	if err := decodeCatalogJSON(r, &request); err != nil {
		writeCatalogError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ingredient, err := s.UpdateIngredient(r.Context(), chi.URLParam(r, "id"), request)
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusOK, ingredient)
}

// HandleDeleteIngredient processes DELETE /v1/ingredients/{id}.
func (s *Service) HandleDeleteIngredient(w http.ResponseWriter, r *http.Request) {
	if err := s.DeleteIngredient(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// HandleListMenuItems processes GET /v1/menu-items.
func (s *Service) HandleListMenuItems(w http.ResponseWriter, r *http.Request) {
	request, err := parseListMenuItemsRequest(r)
	if err != nil {
		writeCatalogError(w, http.StatusBadRequest, err.Error())
		return
	}
	response, err := s.ListMenuItems(r.Context(), request)
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusOK, response)
}

// HandleCreateMenuItem processes POST /v1/menu-items.
func (s *Service) HandleCreateMenuItem(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeCatalogError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request createMenuItemRequest
	if err := decodeCatalogJSON(r, &request); err != nil {
		writeCatalogError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	item, err := s.CreateMenuItem(r.Context(), principal, request)
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusCreated, item)
}

// HandleSeedDemoMenu processes POST /v1/menu-items/seed-demo.
func (s *Service) HandleSeedDemoMenu(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeCatalogError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request seedDemoMenuRequest
	if err := decodeCatalogJSON(r, &request); err != nil {
		writeCatalogError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	response, err := s.SeedDemoMenu(r.Context(), principal, request)
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusCreated, response)
}

// HandleGetMenuItem processes GET /v1/menu-items/{id}.
func (s *Service) HandleGetMenuItem(w http.ResponseWriter, r *http.Request) {
	item, err := s.GetMenuItem(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusOK, item)
}

// HandleUpdateMenuItem processes PATCH /v1/menu-items/{id}.
func (s *Service) HandleUpdateMenuItem(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeCatalogError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request updateMenuItemRequest
	if err := decodeCatalogJSON(r, &request); err != nil {
		writeCatalogError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	item, err := s.UpdateMenuItem(r.Context(), principal, catalogRequestID(r), chi.URLParam(r, "id"), request)
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusOK, item)
}

// HandleDeleteMenuItem processes DELETE /v1/menu-items/{id}.
func (s *Service) HandleDeleteMenuItem(w http.ResponseWriter, r *http.Request) {
	if err := s.DeleteMenuItem(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// HandleGetRecipe processes GET /v1/menu-items/{id}/recipe.
func (s *Service) HandleGetRecipe(w http.ResponseWriter, r *http.Request) {
	response, err := s.GetRecipe(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusOK, response)
}

// HandleSetRecipe processes PUT /v1/menu-items/{id}/recipe.
func (s *Service) HandleSetRecipe(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeCatalogError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var request setRecipeRequest
	if err := decodeCatalogJSON(r, &request); err != nil {
		writeCatalogError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	response, err := s.SetRecipe(r.Context(), principal, catalogRequestID(r), chi.URLParam(r, "id"), request)
	if err != nil {
		writeCatalogServiceError(w, err)
		return
	}

	writeCatalogJSON(w, http.StatusOK, response)
}

func (s *Service) ListIngredients(ctx context.Context, request listIngredientsRequest) (ListIngredientsResponse, error) {
	if err := s.validate(); err != nil {
		return ListIngredientsResponse{}, err
	}
	limit := normalizeLimit(request.Limit)

	response := ListIngredientsResponse{
		Ingredients: []Ingredient{},
		Limit:       limit,
	}
	err := s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(txCtx, `
			SELECT id::text, name, unit, created_at
			FROM ingredients
			ORDER BY name, id
			LIMIT $1
		`, limit)
		if err != nil {
			return fmt.Errorf("list ingredients: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			ingredient, err := scanIngredient(rows)
			if err != nil {
				return err
			}
			response.Ingredients = append(response.Ingredients, ingredient)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("list ingredient rows: %w", err)
		}

		return nil
	})
	if err != nil {
		return ListIngredientsResponse{}, err
	}

	return response, nil
}

func (s *Service) CreateIngredient(ctx context.Context, principal auth.Principal, request createIngredientRequest) (Ingredient, error) {
	if err := s.validate(); err != nil {
		return Ingredient{}, err
	}
	normalized, err := normalizeCreateIngredient(request)
	if err != nil {
		return Ingredient{}, err
	}

	var ingredient Ingredient
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(txCtx, `
			INSERT INTO ingredients (org_id, name, unit)
			VALUES ($1, $2, $3)
			RETURNING id::text, name, unit, created_at
		`, principal.OrgID, normalized.Name, normalized.Unit)

		var err error
		ingredient, err = scanIngredient(row)
		return err
	})
	if err != nil {
		return Ingredient{}, err
	}

	return ingredient, nil
}

func (s *Service) GetIngredient(ctx context.Context, id string) (Ingredient, error) {
	if err := s.validate(); err != nil {
		return Ingredient{}, err
	}
	id, err := requireUUID(id)
	if err != nil {
		return Ingredient{}, fmt.Errorf("%w: ingredient id", ErrInvalidRequest)
	}

	var ingredient Ingredient
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		var err error
		ingredient, err = queryIngredient(txCtx, tx, id)
		return err
	})
	if err != nil {
		return Ingredient{}, err
	}

	return ingredient, nil
}

func (s *Service) UpdateIngredient(ctx context.Context, id string, request updateIngredientRequest) (Ingredient, error) {
	if err := s.validate(); err != nil {
		return Ingredient{}, err
	}
	id, err := requireUUID(id)
	if err != nil {
		return Ingredient{}, fmt.Errorf("%w: ingredient id", ErrInvalidRequest)
	}
	normalized, err := normalizeUpdateIngredient(request)
	if err != nil {
		return Ingredient{}, err
	}

	var ingredient Ingredient
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		existing, err := queryIngredient(txCtx, tx, id)
		if err != nil {
			return err
		}
		name := existing.Name
		unit := existing.Unit
		if normalized.Name != nil {
			name = *normalized.Name
		}
		if normalized.Unit != nil {
			unit = *normalized.Unit
		}

		row := tx.QueryRow(txCtx, `
			UPDATE ingredients
			SET name = $2, unit = $3
			WHERE id = $1
			RETURNING id::text, name, unit, created_at
		`, id, name, unit)
		ingredient, err = scanIngredient(row)
		return err
	})
	if err != nil {
		return Ingredient{}, err
	}

	return ingredient, nil
}

func (s *Service) DeleteIngredient(ctx context.Context, id string) error {
	if err := s.validate(); err != nil {
		return err
	}
	id, err := requireUUID(id)
	if err != nil {
		return fmt.Errorf("%w: ingredient id", ErrInvalidRequest)
	}

	return s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(txCtx, `DELETE FROM ingredients WHERE id = $1`, id)
		if err != nil {
			return fmt.Errorf("delete ingredient: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return ErrNotFound
		}

		return nil
	})
}

func (s *Service) ListMenuItems(ctx context.Context, request listMenuItemsRequest) (ListMenuItemsResponse, error) {
	if err := s.validate(); err != nil {
		return ListMenuItemsResponse{}, err
	}
	normalized, err := normalizeListMenuItems(request)
	if err != nil {
		return ListMenuItemsResponse{}, err
	}

	response := ListMenuItemsResponse{
		MenuItems: []MenuItem{},
		Limit:     normalized.Limit,
	}
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		items, err := queryMenuItems(txCtx, tx, normalized)
		if err != nil {
			return err
		}
		response.MenuItems = items
		return nil
	})
	if err != nil {
		return ListMenuItemsResponse{}, err
	}

	return response, nil
}

func (s *Service) CreateMenuItem(ctx context.Context, principal auth.Principal, request createMenuItemRequest) (MenuItem, error) {
	if err := s.validate(); err != nil {
		return MenuItem{}, err
	}
	normalized, err := normalizeCreateMenuItem(request)
	if err != nil {
		return MenuItem{}, err
	}
	active := true
	if normalized.Active != nil {
		active = *normalized.Active
	}

	var item MenuItem
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		row := tx.QueryRow(txCtx, `
			INSERT INTO menu_items (
				org_id,
				outlet_id,
				name,
				price_minor,
				category,
				hsn_sac_code,
				active
			)
			VALUES ($1, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7)
			RETURNING id::text, outlet_id::text, name, price_minor, category, hsn_sac_code, active, created_at
		`, principal.OrgID, optionalStringValue(normalized.OutletID), normalized.Name, normalized.PriceMinor, normalized.Category, normalized.HSNSACCode, active)

		var err error
		item, err = scanMenuItem(row)
		return err
	})
	if err != nil {
		return MenuItem{}, err
	}

	return item, nil
}

func (s *Service) SeedDemoMenu(ctx context.Context, principal auth.Principal, request seedDemoMenuRequest) (SeedDemoMenuResponse, error) {
	if err := s.validate(); err != nil {
		return SeedDemoMenuResponse{}, err
	}
	outletID, err := requireUUID(request.OutletID)
	if err != nil {
		return SeedDemoMenuResponse{}, fmt.Errorf("%w: outlet_id", ErrInvalidRequest)
	}

	response := SeedDemoMenuResponse{
		MenuItems: []MenuItem{},
	}
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		if err := ensureOutletVisible(txCtx, tx, outletID); err != nil {
			return err
		}

		for _, demo := range demoMenuItems() {
			item, created, err := seedDemoMenuItem(txCtx, tx, principal.OrgID, outletID, demo)
			if err != nil {
				return err
			}
			if created {
				response.Created++
			} else {
				response.Existing++
			}
			response.MenuItems = append(response.MenuItems, item)
		}

		return nil
	})
	if err != nil {
		return SeedDemoMenuResponse{}, err
	}

	return response, nil
}

func (s *Service) GetMenuItem(ctx context.Context, id string) (MenuItem, error) {
	if err := s.validate(); err != nil {
		return MenuItem{}, err
	}
	id, err := requireUUID(id)
	if err != nil {
		return MenuItem{}, fmt.Errorf("%w: menu item id", ErrInvalidRequest)
	}

	var item MenuItem
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		var err error
		item, err = queryMenuItem(txCtx, tx, id)
		return err
	})
	if err != nil {
		return MenuItem{}, err
	}

	return item, nil
}

func (s *Service) UpdateMenuItem(ctx context.Context, principal auth.Principal, requestID string, id string, request updateMenuItemRequest) (MenuItem, error) {
	if err := s.validate(); err != nil {
		return MenuItem{}, err
	}
	id, err := requireUUID(id)
	if err != nil {
		return MenuItem{}, fmt.Errorf("%w: menu item id", ErrInvalidRequest)
	}
	normalized, err := normalizeUpdateMenuItem(request)
	if err != nil {
		return MenuItem{}, err
	}

	var item MenuItem
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		existing, err := queryMenuItem(txCtx, tx, id)
		if err != nil {
			return err
		}

		outletID := existing.OutletID
		name := existing.Name
		priceMinor := existing.PriceMinor
		category := existing.Category
		hsn := existing.HSNSACCode
		active := existing.Active
		if normalized.OutletID != nil {
			outletID = normalized.OutletID
		}
		if normalized.Name != nil {
			name = *normalized.Name
		}
		if normalized.PriceMinor != nil {
			priceMinor = *normalized.PriceMinor
		}
		if normalized.Category != nil {
			category = *normalized.Category
		}
		if normalized.HSNSACCode != nil {
			hsn = *normalized.HSNSACCode
		}
		if normalized.Active != nil {
			active = *normalized.Active
		}

		row := tx.QueryRow(txCtx, `
			UPDATE menu_items
			SET outlet_id = NULLIF($2, '')::uuid,
				name = $3,
				price_minor = $4,
				category = $5,
				hsn_sac_code = $6,
				active = $7
			WHERE id = $1
			RETURNING id::text, outlet_id::text, name, price_minor, category, hsn_sac_code, active, created_at
		`, id, optionalStringValue(outletID), name, priceMinor, category, hsn, active)
		item, err = scanMenuItem(row)
		if err != nil {
			return err
		}

		if existing.PriceMinor != item.PriceMinor {
			if err := audit.Record(txCtx, tx, audit.Event{
				OrgID:       principal.OrgID,
				ActorUserID: principal.UserID,
				Action:      priceChangeAuditAction,
				TargetType:  "menu_item",
				TargetID:    item.ID,
				Before: map[string]any{
					"price_minor": existing.PriceMinor,
				},
				After: map[string]any{
					"price_minor": item.PriceMinor,
				},
				RequestID: requestID,
			}); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return MenuItem{}, err
	}

	return item, nil
}

func (s *Service) DeleteMenuItem(ctx context.Context, id string) error {
	if err := s.validate(); err != nil {
		return err
	}
	id, err := requireUUID(id)
	if err != nil {
		return fmt.Errorf("%w: menu item id", ErrInvalidRequest)
	}

	return s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(txCtx, `DELETE FROM menu_items WHERE id = $1`, id)
		if err != nil {
			return fmt.Errorf("delete menu item: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return ErrNotFound
		}

		return nil
	})
}

func (s *Service) GetRecipe(ctx context.Context, menuItemID string) (RecipeResponse, error) {
	if err := s.validate(); err != nil {
		return RecipeResponse{}, err
	}
	menuItemID, err := requireUUID(menuItemID)
	if err != nil {
		return RecipeResponse{}, fmt.Errorf("%w: menu item id", ErrInvalidRequest)
	}

	var response RecipeResponse
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		item, err := queryMenuItem(txCtx, tx, menuItemID)
		if err != nil {
			return err
		}
		ingredients, err := queryRecipeIngredients(txCtx, tx, menuItemID)
		if err != nil {
			return err
		}

		response = RecipeResponse{
			MenuItem:    item,
			Ingredients: ingredients,
		}
		return nil
	})
	if err != nil {
		return RecipeResponse{}, err
	}

	return response, nil
}

func (s *Service) SetRecipe(ctx context.Context, principal auth.Principal, requestID string, menuItemID string, request setRecipeRequest) (RecipeResponse, error) {
	if err := s.validate(); err != nil {
		return RecipeResponse{}, err
	}
	menuItemID, err := requireUUID(menuItemID)
	if err != nil {
		return RecipeResponse{}, fmt.Errorf("%w: menu item id", ErrInvalidRequest)
	}
	normalized, err := normalizeSetRecipe(request)
	if err != nil {
		return RecipeResponse{}, err
	}

	var response RecipeResponse
	err = s.database.Tx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		item, err := queryMenuItem(txCtx, tx, menuItemID)
		if err != nil {
			return err
		}
		before, err := queryRecipeIngredients(txCtx, tx, menuItemID)
		if err != nil {
			return err
		}
		for _, ingredient := range normalized.Ingredients {
			if _, err := queryIngredient(txCtx, tx, ingredient.IngredientID); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(txCtx, `DELETE FROM recipes WHERE menu_item_id = $1`, menuItemID); err != nil {
			return fmt.Errorf("clear recipe: %w", err)
		}
		for _, ingredient := range normalized.Ingredients {
			if _, err := tx.Exec(txCtx, `
				INSERT INTO recipes (org_id, menu_item_id, ingredient_id, qty_per_unit)
				VALUES ($1, $2, $3, $4::numeric)
			`, principal.OrgID, menuItemID, ingredient.IngredientID, string(ingredient.QtyPerUnit)); err != nil {
				return fmt.Errorf("insert recipe ingredient: %w", err)
			}
		}

		after, err := queryRecipeIngredients(txCtx, tx, menuItemID)
		if err != nil {
			return err
		}
		if err := audit.Record(txCtx, tx, audit.Event{
			OrgID:       principal.OrgID,
			ActorUserID: principal.UserID,
			Action:      recipeReplaceAuditAction,
			TargetType:  "menu_item",
			TargetID:    menuItemID,
			Before: map[string]any{
				"ingredients": before,
			},
			After: map[string]any{
				"ingredients": after,
			},
			RequestID: requestID,
		}); err != nil {
			return err
		}

		response = RecipeResponse{
			MenuItem:    item,
			Ingredients: after,
		}
		return nil
	})
	if err != nil {
		return RecipeResponse{}, err
	}

	return response, nil
}

func (s *Service) validate() error {
	if s == nil || s.database == nil {
		return fmt.Errorf("catalog service is not configured")
	}

	return nil
}

func parseListIngredientsRequest(r *http.Request) (listIngredientsRequest, error) {
	limit, err := parseLimit(r.URL.Query().Get("limit"))
	if err != nil {
		return listIngredientsRequest{}, err
	}

	return listIngredientsRequest{Limit: limit}, nil
}

func parseListMenuItemsRequest(r *http.Request) (listMenuItemsRequest, error) {
	values := r.URL.Query()
	request := listMenuItemsRequest{
		OutletID: strings.TrimSpace(values.Get("outlet_id")),
	}
	if rawActive := strings.TrimSpace(values.Get("active")); rawActive != "" {
		active, err := strconv.ParseBool(rawActive)
		if err != nil {
			return listMenuItemsRequest{}, fmt.Errorf("active must be true or false")
		}
		request.Active = &active
	}
	limit, err := parseLimit(values.Get("limit"))
	if err != nil {
		return listMenuItemsRequest{}, err
	}
	request.Limit = limit

	return request, nil
}

func parseLimit(value string) (int, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	limit, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("limit must be an integer")
	}

	return limit, nil
}

func normalizeLimit(limit int) int {
	if limit == 0 {
		return defaultCatalogLimit
	}
	if limit < 0 || limit > maxCatalogLimit {
		return defaultCatalogLimit
	}

	return limit
}

func normalizeListMenuItems(request listMenuItemsRequest) (listMenuItemsRequest, error) {
	var err error
	if request.OutletID != "" {
		request.OutletID, err = requireUUID(request.OutletID)
		if err != nil {
			return listMenuItemsRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidRequest)
		}
	}
	request.Limit = normalizeLimit(request.Limit)

	return request, nil
}

func normalizeCreateIngredient(request createIngredientRequest) (createIngredientRequest, error) {
	request.Name = strings.TrimSpace(request.Name)
	request.Unit = strings.TrimSpace(request.Unit)
	if request.Name == "" {
		return createIngredientRequest{}, fmt.Errorf("%w: name", ErrInvalidRequest)
	}
	if request.Unit == "" {
		return createIngredientRequest{}, fmt.Errorf("%w: unit", ErrInvalidRequest)
	}

	return request, nil
}

func normalizeUpdateIngredient(request updateIngredientRequest) (updateIngredientRequest, error) {
	if request.Name == nil && request.Unit == nil {
		return updateIngredientRequest{}, fmt.Errorf("%w: no ingredient fields", ErrInvalidRequest)
	}
	if request.Name != nil {
		name := strings.TrimSpace(*request.Name)
		if name == "" {
			return updateIngredientRequest{}, fmt.Errorf("%w: name", ErrInvalidRequest)
		}
		request.Name = &name
	}
	if request.Unit != nil {
		unit := strings.TrimSpace(*request.Unit)
		if unit == "" {
			return updateIngredientRequest{}, fmt.Errorf("%w: unit", ErrInvalidRequest)
		}
		request.Unit = &unit
	}

	return request, nil
}

func normalizeCreateMenuItem(request createMenuItemRequest) (createMenuItemRequest, error) {
	var err error
	if request.OutletID != nil {
		outletID := strings.TrimSpace(*request.OutletID)
		if outletID != "" {
			outletID, err = requireUUID(outletID)
			if err != nil {
				return createMenuItemRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidRequest)
			}
		}
		request.OutletID = &outletID
	}
	request.Name = strings.TrimSpace(request.Name)
	request.Category = strings.TrimSpace(request.Category)
	request.HSNSACCode = strings.TrimSpace(request.HSNSACCode)
	if request.Name == "" {
		return createMenuItemRequest{}, fmt.Errorf("%w: name", ErrInvalidRequest)
	}
	if request.PriceMinor < 0 {
		return createMenuItemRequest{}, fmt.Errorf("%w: price_minor", ErrInvalidRequest)
	}
	if request.Category == "" {
		return createMenuItemRequest{}, fmt.Errorf("%w: category", ErrInvalidRequest)
	}
	if request.HSNSACCode == "" {
		return createMenuItemRequest{}, fmt.Errorf("%w: hsn_sac_code", ErrInvalidRequest)
	}

	return request, nil
}

func normalizeUpdateMenuItem(request updateMenuItemRequest) (updateMenuItemRequest, error) {
	if request.OutletID == nil && request.Name == nil && request.PriceMinor == nil && request.Category == nil && request.HSNSACCode == nil && request.Active == nil {
		return updateMenuItemRequest{}, fmt.Errorf("%w: no menu item fields", ErrInvalidRequest)
	}
	var err error
	if request.OutletID != nil {
		outletID := strings.TrimSpace(*request.OutletID)
		if outletID != "" {
			outletID, err = requireUUID(outletID)
			if err != nil {
				return updateMenuItemRequest{}, fmt.Errorf("%w: outlet_id", ErrInvalidRequest)
			}
		}
		request.OutletID = &outletID
	}
	if request.Name != nil {
		name := strings.TrimSpace(*request.Name)
		if name == "" {
			return updateMenuItemRequest{}, fmt.Errorf("%w: name", ErrInvalidRequest)
		}
		request.Name = &name
	}
	if request.PriceMinor != nil && *request.PriceMinor < 0 {
		return updateMenuItemRequest{}, fmt.Errorf("%w: price_minor", ErrInvalidRequest)
	}
	if request.Category != nil {
		category := strings.TrimSpace(*request.Category)
		if category == "" {
			return updateMenuItemRequest{}, fmt.Errorf("%w: category", ErrInvalidRequest)
		}
		request.Category = &category
	}
	if request.HSNSACCode != nil {
		hsn := strings.TrimSpace(*request.HSNSACCode)
		if hsn == "" {
			return updateMenuItemRequest{}, fmt.Errorf("%w: hsn_sac_code", ErrInvalidRequest)
		}
		request.HSNSACCode = &hsn
	}

	return request, nil
}

func normalizeSetRecipe(request setRecipeRequest) (setRecipeRequest, error) {
	if request.Ingredients == nil {
		return setRecipeRequest{}, fmt.Errorf("%w: ingredients", ErrInvalidRequest)
	}
	if len(request.Ingredients) > maxCatalogLimit {
		return setRecipeRequest{}, fmt.Errorf("%w: too many ingredients", ErrInvalidRequest)
	}

	seen := map[string]struct{}{}
	for index, ingredient := range request.Ingredients {
		ingredientID, err := requireUUID(ingredient.IngredientID)
		if err != nil {
			return setRecipeRequest{}, fmt.Errorf("%w: ingredient_id", ErrInvalidRequest)
		}
		if _, ok := seen[ingredientID]; ok {
			return setRecipeRequest{}, fmt.Errorf("%w: duplicate ingredient_id", ErrInvalidRequest)
		}
		seen[ingredientID] = struct{}{}

		quantity, err := normalizeRecipeQuantity(string(ingredient.QtyPerUnit))
		if err != nil {
			return setRecipeRequest{}, err
		}
		request.Ingredients[index] = recipeIngredientRequest{
			IngredientID: ingredientID,
			QtyPerUnit:   recipeQuantity(quantity),
		}
	}

	return request, nil
}

func normalizeRecipeQuantity(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") {
		return "", fmt.Errorf("%w: qty_per_unit", ErrInvalidRequest)
	}

	parts := strings.Split(value, ".")
	if len(parts) > 2 || parts[0] == "" || len(parts[0]) > 10 {
		return "", fmt.Errorf("%w: qty_per_unit", ErrInvalidRequest)
	}
	for _, char := range parts[0] {
		if char < '0' || char > '9' {
			return "", fmt.Errorf("%w: qty_per_unit", ErrInvalidRequest)
		}
	}
	if len(parts) == 2 {
		if parts[1] == "" || len(parts[1]) > 4 {
			return "", fmt.Errorf("%w: qty_per_unit", ErrInvalidRequest)
		}
		for _, char := range parts[1] {
			if char < '0' || char > '9' {
				return "", fmt.Errorf("%w: qty_per_unit", ErrInvalidRequest)
			}
		}
	}

	quantity, err := strconv.ParseFloat(value, 64)
	if err != nil || quantity <= 0 {
		return "", fmt.Errorf("%w: qty_per_unit", ErrInvalidRequest)
	}

	return value, nil
}

func (q *recipeQuantity) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" {
		return fmt.Errorf("qty_per_unit is required")
	}
	if strings.HasPrefix(raw, `"`) {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		raw = text
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("qty_per_unit is required")
	}
	*q = recipeQuantity(raw)

	return nil
}

func queryIngredient(ctx context.Context, tx pgx.Tx, id string) (Ingredient, error) {
	row := tx.QueryRow(ctx, `
		SELECT id::text, name, unit, created_at
		FROM ingredients
		WHERE id = $1
	`, id)

	ingredient, err := scanIngredient(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Ingredient{}, ErrNotFound
		}

		return Ingredient{}, err
	}

	return ingredient, nil
}

func queryMenuItem(ctx context.Context, tx pgx.Tx, id string) (MenuItem, error) {
	row := tx.QueryRow(ctx, `
		SELECT id::text, outlet_id::text, name, price_minor, category, hsn_sac_code, active, created_at
		FROM menu_items
		WHERE id = $1
	`, id)

	item, err := scanMenuItem(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return MenuItem{}, ErrNotFound
		}

		return MenuItem{}, err
	}

	return item, nil
}

func queryMenuItems(ctx context.Context, tx pgx.Tx, request listMenuItemsRequest) ([]MenuItem, error) {
	where := []string{"TRUE"}
	args := []any{}
	addFilter := func(condition string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(condition, len(args)))
	}
	if request.OutletID != "" {
		addFilter("(outlet_id = $%d OR outlet_id IS NULL)", request.OutletID)
	}
	if request.Active != nil {
		addFilter("active = $%d", *request.Active)
	}

	args = append(args, request.Limit)
	query := fmt.Sprintf(`
		SELECT id::text, outlet_id::text, name, price_minor, category, hsn_sac_code, active, created_at
		FROM menu_items
		WHERE %s
		ORDER BY category, name, id
		LIMIT $%d
	`, strings.Join(where, " AND "), len(args))

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list menu items: %w", err)
	}
	defer rows.Close()

	items := []MenuItem{}
	for rows.Next() {
		item, err := scanMenuItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list menu item rows: %w", err)
	}

	return items, nil
}

func queryRecipeIngredients(ctx context.Context, tx pgx.Tx, menuItemID string) ([]RecipeIngredient, error) {
	rows, err := tx.Query(ctx, `
		SELECT r.id::text,
			r.ingredient_id::text,
			i.name,
			i.unit,
			r.qty_per_unit::text,
			r.created_at
		FROM recipes r
		JOIN ingredients i
			ON i.org_id = r.org_id
			AND i.id = r.ingredient_id
		WHERE r.menu_item_id = $1
		ORDER BY i.name, r.ingredient_id
	`, menuItemID)
	if err != nil {
		return nil, fmt.Errorf("list recipe ingredients: %w", err)
	}
	defer rows.Close()

	ingredients := []RecipeIngredient{}
	for rows.Next() {
		ingredient, err := scanRecipeIngredient(rows)
		if err != nil {
			return nil, err
		}
		ingredients = append(ingredients, ingredient)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list recipe ingredient rows: %w", err)
	}

	return ingredients, nil
}

func ensureOutletVisible(ctx context.Context, tx pgx.Tx, outletID string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM outlets
			WHERE id = $1
		)
	`, outletID).Scan(&exists); err != nil {
		return fmt.Errorf("check outlet: %w", err)
	}
	if !exists {
		return ErrNotFound
	}

	return nil
}

func seedDemoMenuItem(ctx context.Context, tx pgx.Tx, orgID string, outletID string, demo demoMenuItem) (MenuItem, bool, error) {
	row := tx.QueryRow(ctx, `
		SELECT id::text, outlet_id::text, name, price_minor, category, hsn_sac_code, active, created_at
		FROM menu_items
		WHERE outlet_id = $1
			AND lower(name) = lower($2)
			AND category = $3
		ORDER BY created_at
		LIMIT 1
	`, outletID, demo.Name, demo.Category)

	item, err := scanMenuItem(row)
	if err == nil {
		return item, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return MenuItem{}, false, err
	}

	row = tx.QueryRow(ctx, `
		INSERT INTO menu_items (
			org_id,
			outlet_id,
			name,
			price_minor,
			category,
			hsn_sac_code,
			active
		)
		VALUES ($1, $2, $3, $4, $5, $6, true)
		RETURNING id::text, outlet_id::text, name, price_minor, category, hsn_sac_code, active, created_at
	`, orgID, outletID, demo.Name, demo.PriceMinor, demo.Category, demo.HSNSACCode)
	item, err = scanMenuItem(row)
	if err != nil {
		return MenuItem{}, false, err
	}

	return item, true, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanIngredient(row scanner) (Ingredient, error) {
	var ingredient Ingredient
	if err := row.Scan(&ingredient.ID, &ingredient.Name, &ingredient.Unit, &ingredient.CreatedAt); err != nil {
		return Ingredient{}, fmt.Errorf("scan ingredient: %w", err)
	}

	return ingredient, nil
}

func scanRecipeIngredient(row scanner) (RecipeIngredient, error) {
	var ingredient RecipeIngredient
	if err := row.Scan(
		&ingredient.ID,
		&ingredient.IngredientID,
		&ingredient.IngredientName,
		&ingredient.Unit,
		&ingredient.QtyPerUnit,
		&ingredient.CreatedAt,
	); err != nil {
		return RecipeIngredient{}, fmt.Errorf("scan recipe ingredient: %w", err)
	}

	return ingredient, nil
}

func scanMenuItem(row scanner) (MenuItem, error) {
	var item MenuItem
	var outletID pgtype.Text
	if err := row.Scan(
		&item.ID,
		&outletID,
		&item.Name,
		&item.PriceMinor,
		&item.Category,
		&item.HSNSACCode,
		&item.Active,
		&item.CreatedAt,
	); err != nil {
		return MenuItem{}, fmt.Errorf("scan menu item: %w", err)
	}
	item.OutletID = textPtr(outletID)

	return item, nil
}

func requireUUID(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) != 36 {
		return "", fmt.Errorf("uuid length")
	}
	for index, char := range value {
		switch index {
		case 8, 13, 18, 23:
			if char != '-' {
				return "", fmt.Errorf("uuid hyphen")
			}
		default:
			if !isLowerHex(char) {
				return "", fmt.Errorf("uuid hex")
			}
		}
	}

	return value, nil
}

func isLowerHex(char rune) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f'
}

func optionalStringValue(value *string) string {
	if value == nil {
		return ""
	}

	return strings.TrimSpace(*value)
}

func textPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	text := value.String

	return &text
}

func decodeCatalogJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}

	return nil
}

func catalogRequestID(r *http.Request) string {
	requestID := httplog.RequestIDFromContext(r.Context())
	if strings.TrimSpace(requestID) != "" {
		return requestID
	}
	requestID = strings.TrimSpace(r.Header.Get(httplog.RequestIDHeader))
	if requestID != "" {
		return requestID
	}

	return "catalog-request"
}

func writeCatalogServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeCatalogError(w, http.StatusNotFound, "catalog record not found")
	case errors.Is(err, ErrInvalidRequest):
		writeCatalogError(w, http.StatusBadRequest, "invalid catalog request")
	default:
		slog.Default().Error("catalog service failed", "error", err)
		writeCatalogError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeCatalogError(w http.ResponseWriter, status int, message string) {
	writeCatalogJSON(w, status, map[string]string{"error": message})
}

func writeCatalogJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Default().Error("write catalog json response", "error", err)
	}
}

type demoMenuItem struct {
	Name       string
	PriceMinor int64
	Category   string
	HSNSACCode string
}

func demoMenuItems() []demoMenuItem {
	const restaurantServiceHSN = "996331"

	return []demoMenuItem{
		{Name: "Filter Coffee", PriceMinor: 5000, Category: "Beverages", HSNSACCode: restaurantServiceHSN},
		{Name: "Masala Chai", PriceMinor: 4000, Category: "Beverages", HSNSACCode: restaurantServiceHSN},
		{Name: "Fresh Lime Soda", PriceMinor: 7000, Category: "Beverages", HSNSACCode: restaurantServiceHSN},
		{Name: "Idli Sambar", PriceMinor: 9000, Category: "South Indian", HSNSACCode: restaurantServiceHSN},
		{Name: "Masala Dosa", PriceMinor: 14000, Category: "South Indian", HSNSACCode: restaurantServiceHSN},
		{Name: "Medu Vada", PriceMinor: 8500, Category: "South Indian", HSNSACCode: restaurantServiceHSN},
		{Name: "Gobi Manchurian", PriceMinor: 18000, Category: "Starters", HSNSACCode: restaurantServiceHSN},
		{Name: "Paneer Tikka", PriceMinor: 24000, Category: "Starters", HSNSACCode: restaurantServiceHSN},
		{Name: "Paneer Butter Masala", PriceMinor: 28000, Category: "Mains", HSNSACCode: restaurantServiceHSN},
		{Name: "Dal Tadka", PriceMinor: 19000, Category: "Mains", HSNSACCode: restaurantServiceHSN},
		{Name: "Veg Biryani", PriceMinor: 24000, Category: "Mains", HSNSACCode: restaurantServiceHSN},
		{Name: "Chicken Biryani", PriceMinor: 32000, Category: "Mains", HSNSACCode: restaurantServiceHSN},
		{Name: "Butter Naan", PriceMinor: 6000, Category: "Breads", HSNSACCode: restaurantServiceHSN},
		{Name: "Jeera Rice", PriceMinor: 14000, Category: "Rice", HSNSACCode: restaurantServiceHSN},
		{Name: "Gulab Jamun", PriceMinor: 9000, Category: "Desserts", HSNSACCode: restaurantServiceHSN},
	}
}
