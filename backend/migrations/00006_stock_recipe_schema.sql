-- +goose Up
-- +goose StatementBegin
CREATE TABLE ingredients (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    name text NOT NULL CHECK (name <> ''),
    unit text NOT NULL CHECK (unit <> ''),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id)
);

CREATE TABLE menu_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid,
    name text NOT NULL CHECK (name <> ''),
    price_minor bigint NOT NULL CHECK (price_minor >= 0),
    category text NOT NULL CHECK (category <> ''),
    hsn_sac_code text NOT NULL CHECK (hsn_sac_code <> ''),
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT menu_items_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT
);

CREATE TABLE recipes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    menu_item_id uuid NOT NULL,
    ingredient_id uuid NOT NULL,
    qty_per_unit numeric(14, 4) NOT NULL CHECK (qty_per_unit > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    UNIQUE (org_id, menu_item_id, ingredient_id),
    CONSTRAINT recipes_menu_item_fk
        FOREIGN KEY (org_id, menu_item_id)
        REFERENCES menu_items(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT recipes_ingredient_fk
        FOREIGN KEY (org_id, ingredient_id)
        REFERENCES ingredients(org_id, id)
        ON DELETE RESTRICT
);

CREATE TABLE stock_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    ingredient_id uuid NOT NULL,
    type text NOT NULL CHECK (type IN ('PURCHASE_IN', 'RECIPE_CONSUMED', 'WASTAGE', 'MANUAL_ADJUST', 'STOCKTAKE')),
    qty numeric(14, 4) NOT NULL,
    ref text,
    server_seq bigserial NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    UNIQUE (org_id, server_seq),
    CONSTRAINT stock_events_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT stock_events_ingredient_fk
        FOREIGN KEY (org_id, ingredient_id)
        REFERENCES ingredients(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX ingredients_org_name_idx ON ingredients(org_id, name);
CREATE INDEX menu_items_org_outlet_active_idx ON menu_items(org_id, outlet_id, active);
CREATE INDEX recipes_menu_item_idx ON recipes(org_id, menu_item_id);
CREATE INDEX recipes_ingredient_idx ON recipes(org_id, ingredient_id);
CREATE INDEX stock_events_org_outlet_created_idx ON stock_events(org_id, outlet_id, created_at);
CREATE INDEX stock_events_ingredient_created_idx ON stock_events(org_id, ingredient_id, created_at);

GRANT SELECT, INSERT, UPDATE, DELETE ON
    ingredients,
    menu_items,
    recipes,
    stock_events
TO novotron_app;
GRANT USAGE, SELECT ON SEQUENCE stock_events_server_seq_seq TO novotron_app;

DO $$
DECLARE
    tenant_table text;
    tenant_tables text[] := ARRAY[
        'ingredients',
        'menu_items',
        'recipes',
        'stock_events'
    ];
BEGIN
    FOREACH tenant_table IN ARRAY tenant_tables LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', tenant_table);
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', tenant_table);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (org_id = current_setting(''app.current_org'', true)::uuid) WITH CHECK (org_id = current_setting(''app.current_org'', true)::uuid)',
            tenant_table
        );
    END LOOP;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    tenant_table text;
    tenant_tables text[] := ARRAY[
        'ingredients',
        'menu_items',
        'recipes',
        'stock_events'
    ];
BEGIN
    FOREACH tenant_table IN ARRAY tenant_tables LOOP
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', tenant_table);
        EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', tenant_table);
    END LOOP;
END;
$$;

REVOKE USAGE, SELECT ON SEQUENCE stock_events_server_seq_seq FROM novotron_app;
REVOKE SELECT, INSERT, UPDATE, DELETE ON
    ingredients,
    menu_items,
    recipes,
    stock_events
FROM novotron_app;

DROP TABLE IF EXISTS stock_events;
DROP TABLE IF EXISTS recipes;
DROP TABLE IF EXISTS menu_items;
DROP TABLE IF EXISTS ingredients;
-- +goose StatementEnd
