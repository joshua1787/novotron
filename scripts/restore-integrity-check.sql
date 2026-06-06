\set ON_ERROR_STOP on

CREATE TEMP TABLE restore_test_input (known_bill_number text);
INSERT INTO restore_test_input VALUES (NULLIF(:'known_bill_number', ''));

DO $$
DECLARE
    bad_bill_count integer;
    bad_line_count integer;
    known_bill_number text;
    paid_bill_id uuid;
    paid_bill_net bigint;
    paid_line_total bigint;
    paid_payment_total bigint;
BEGIN
    SELECT restore_test_input.known_bill_number
    INTO known_bill_number
    FROM restore_test_input;

    IF to_regclass('public.organizations') IS NULL THEN
        RAISE EXCEPTION 'organizations table missing after restore';
    END IF;
    IF to_regclass('public.bills') IS NULL THEN
        RAISE EXCEPTION 'bills table missing after restore';
    END IF;
    IF to_regclass('public.events') IS NULL THEN
        RAISE EXCEPTION 'events table missing after restore';
    END IF;

    SELECT count(*)::integer
    INTO bad_bill_count
    FROM bills
    WHERE net_minor <> gross_minor - discount_minor;
    IF bad_bill_count <> 0 THEN
        RAISE EXCEPTION 'bill net reconciliation failed for % bill(s)', bad_bill_count;
    END IF;

    SELECT count(*)::integer
    INTO bad_line_count
    FROM bill_lines
    WHERE line_total_minor <> taxable_minor + cgst_minor + sgst_minor + igst_minor;
    IF bad_line_count <> 0 THEN
        RAISE EXCEPTION 'bill-line tax reconciliation failed for % line(s)', bad_line_count;
    END IF;

    SELECT id, net_minor
    INTO paid_bill_id, paid_bill_net
    FROM (
        SELECT b.id,
               b.net_minor,
               b.created_at,
               CASE WHEN known_bill_number IS NOT NULL AND b.bill_number = known_bill_number THEN 0 ELSE 1 END AS priority
        FROM bills b
        JOIN LATERAL (
            SELECT COALESCE(sum(line_total_minor), 0)::bigint AS total_minor
            FROM bill_lines bl
            WHERE bl.org_id = b.org_id
              AND bl.bill_id = b.id
        ) line_total ON true
        JOIN LATERAL (
            SELECT count(*)::integer AS payment_count,
                   COALESCE(sum(amount_minor), 0)::bigint AS total_minor
            FROM payments p
            WHERE p.org_id = b.org_id
              AND p.bill_id = b.id
        ) payment_total ON true
        WHERE b.status = 'PAID'
          AND payment_total.payment_count > 0
          AND (
              (known_bill_number IS NOT NULL AND b.bill_number = known_bill_number)
              OR (
                  known_bill_number IS NULL
                  AND line_total.total_minor = b.net_minor
                  AND payment_total.total_minor = b.net_minor
              )
          )
    ) candidate
    ORDER BY priority, created_at, id
    LIMIT 1;

    IF paid_bill_id IS NOT NULL THEN
        SELECT COALESCE(sum(line_total_minor), 0)::bigint
        INTO paid_line_total
        FROM bill_lines
        WHERE bill_id = paid_bill_id;

        SELECT COALESCE(sum(amount_minor), 0)::bigint
        INTO paid_payment_total
        FROM payments
        WHERE bill_id = paid_bill_id;

        IF paid_line_total <> paid_bill_net OR paid_payment_total <> paid_bill_net THEN
            RAISE EXCEPTION
                'known bill % failed: net %, lines %, payments %',
                paid_bill_id, paid_bill_net, paid_line_total, paid_payment_total;
        END IF;
    ELSIF known_bill_number IS NOT NULL THEN
        RAISE EXCEPTION 'known bill % was not found or does not have payment evidence', known_bill_number;
    ELSE
        RAISE NOTICE 'no paid bill with payment evidence found; known-bill reconciliation will run after seed-demo or E2E data exists';
    END IF;
END;
$$;

SELECT jsonb_build_object(
    'organizations', (SELECT count(*) FROM organizations),
    'outlets', (SELECT count(*) FROM outlets),
    'staff', (SELECT count(*) FROM staff),
    'bills', (SELECT count(*) FROM bills),
    'events', (SELECT count(*) FROM events)
) AS restored_row_counts;
