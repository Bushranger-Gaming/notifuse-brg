package schema

// The functions of the record of changes (docs/setting-changes.md). One text for the system database and for every workspace database;
// {{...}} are the limits and the secret names, set from the constants of setting_changes.go when the text is used, so the Go code,
// its tests and the database share one list.

var settingChangeFunctionTemplates = []string{
	`CREATE OR REPLACE FUNCTION setting_changes_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
	IF TG_OP = 'DELETE' AND coalesce(current_setting('brg.cleaning', true), '') = 'on' THEN
		RETURN OLD;
	END IF;
	RAISE EXCEPTION 'setting_changes is written by its trigger and kept by clean_setting_changes() only';
END
$$`,
	`CREATE OR REPLACE FUNCTION clean_setting_changes(p_days integer) RETURNS bigint
LANGUAGE plpgsql AS $$
DECLARE
	v_deleted bigint;
BEGIN
	IF p_days IS NULL OR p_days < 1 THEN
		RAISE EXCEPTION 'clean_setting_changes needs a number of days of at least 1';
	END IF;
	PERFORM set_config('brg.cleaning', 'on', true);
	DELETE FROM setting_changes WHERE at < now() - make_interval(days => p_days);
	GET DIAGNOSTICS v_deleted = ROW_COUNT;
	PERFORM set_config('brg.cleaning', 'off', true);
	RETURN v_deleted;
END
$$`,
	`CREATE OR REPLACE FUNCTION setting_changes_hidden_key(p_key text) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(p_key, '') ~* '({{SECRET_NAMES}})'
$$`,
	`CREATE OR REPLACE FUNCTION setting_changes_clean(p_value jsonb) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	v_text text;
BEGIN
	IF p_value IS NOT NULL AND jsonb_typeof(p_value) = 'string' THEN
		v_text := p_value #>> '{}';
		IF v_text ~* '^[a-z][a-z0-9+.-]*://' THEN
			v_text := regexp_replace(v_text, '^([A-Za-z][A-Za-z0-9+.-]*://)[^/@?#]*@', '\1');
			v_text := regexp_replace(v_text, '[?#].*$', '');
			RETURN to_jsonb(v_text);
		END IF;
	END IF;
	RETURN p_value;
END
$$`,
	`CREATE OR REPLACE FUNCTION setting_changes_entry(p_key text, p_old jsonb, p_new jsonb) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	v_old jsonb := setting_changes_clean(p_old);
	v_new jsonb := setting_changes_clean(p_new);
	v_entry jsonb := '{}'::jsonb;
	v_length integer;
BEGIN
	IF setting_changes_hidden_key(p_key) THEN
		RETURN '{"changed": true}'::jsonb;
	END IF;
	IF (jsonb_typeof(v_old) IN ('array', 'object') AND v_old::text ~* '://')
		OR (jsonb_typeof(v_new) IN ('array', 'object') AND v_new::text ~* '://') THEN
		RETURN '{"changed": true}'::jsonb;
	END IF;
	IF v_old IS NOT NULL THEN
		v_length := octet_length(v_old::text);
		IF v_length > {{MAX_BYTES}} THEN
			v_entry := v_entry || jsonb_build_object('old_length', v_length, 'changed', true);
		ELSE
			v_entry := v_entry || jsonb_build_object('old', v_old);
		END IF;
	END IF;
	IF v_new IS NOT NULL THEN
		v_length := octet_length(v_new::text);
		IF v_length > {{MAX_BYTES}} THEN
			v_entry := v_entry || jsonb_build_object('new_length', v_length, 'changed', true);
		ELSE
			v_entry := v_entry || jsonb_build_object('new', v_new);
		END IF;
	END IF;
	RETURN v_entry;
END
$$`,
	`CREATE OR REPLACE FUNCTION setting_changes_walk(p_path text, p_key text, p_old jsonb, p_new jsonb)
RETURNS TABLE(path text, entry jsonb)
LANGUAGE plpgsql AS $$
DECLARE
	v_old jsonb := NULLIF(p_old, 'null'::jsonb);
	v_new jsonb := NULLIF(p_new, 'null'::jsonb);
	v_old_type text;
	v_new_type text;
	v_child text;
	v_side jsonb;
	r record;
BEGIN
	IF v_old IS NOT DISTINCT FROM v_new THEN
		RETURN;
	END IF;
	v_old_type := jsonb_typeof(v_old);
	v_new_type := jsonb_typeof(v_new);

	IF coalesce(v_old_type, 'object') = 'object' AND coalesce(v_new_type, 'object') = 'object' THEN
		FOR r IN
			SELECT k.name AS name, NULLIF(v_old -> k.name, 'null'::jsonb) AS o, NULLIF(v_new -> k.name, 'null'::jsonb) AS n
			FROM (
				SELECT jsonb_object_keys(coalesce(v_old, '{}'::jsonb)) AS name
				UNION
				SELECT jsonb_object_keys(coalesce(v_new, '{}'::jsonb))
			) AS k
			ORDER BY k.name
		LOOP
			IF r.o IS NOT DISTINCT FROM r.n THEN
				CONTINUE;
			END IF;
			-- A step moved on the canvas, or stamped again, is no change of a setting.
			IF left(p_path, 5) = 'nodes' AND r.name IN ('position', 'created_at') THEN
				CONTINUE;
			END IF;
			v_child := CASE WHEN p_path = '' THEN r.name ELSE p_path || '.' || r.name END;
			IF setting_changes_hidden_key(r.name) THEN
				path := v_child;
				entry := '{"changed": true}'::jsonb;
				RETURN NEXT;
			ELSE
				RETURN QUERY SELECT * FROM setting_changes_walk(v_child, r.name, r.o, r.n);
			END IF;
		END LOOP;
	ELSIF coalesce(v_old_type, 'array') = 'array' AND coalesce(v_new_type, 'array') = 'array'
		AND (
			EXISTS (SELECT 1 FROM jsonb_array_elements(coalesce(v_old, '[]'::jsonb)) AS e WHERE jsonb_typeof(e) = 'object')
			OR EXISTS (SELECT 1 FROM jsonb_array_elements(coalesce(v_new, '[]'::jsonb)) AS e WHERE jsonb_typeof(e) = 'object')
		) THEN
		FOR r IN
			WITH o AS (
				SELECT CASE WHEN s.id IS NULL THEN '#' || (s.ord - 1) WHEN s.rn = 1 THEN s.id ELSE s.id || '~' || s.rn END AS k, s.e AS v
				FROM (
					SELECT e, ord, e ->> 'id' AS id, row_number() OVER (PARTITION BY e ->> 'id' ORDER BY ord) AS rn
					FROM jsonb_array_elements(coalesce(v_old, '[]'::jsonb)) WITH ORDINALITY AS t(e, ord)
				) AS s
			), n AS (
				SELECT CASE WHEN s.id IS NULL THEN '#' || (s.ord - 1) WHEN s.rn = 1 THEN s.id ELSE s.id || '~' || s.rn END AS k, s.e AS v
				FROM (
					SELECT e, ord, e ->> 'id' AS id, row_number() OVER (PARTITION BY e ->> 'id' ORDER BY ord) AS rn
					FROM jsonb_array_elements(coalesce(v_new, '[]'::jsonb)) WITH ORDINALITY AS t(e, ord)
				) AS s
			)
			SELECT coalesce(o.k, n.k) AS name, NULLIF(o.v, 'null'::jsonb) AS o, NULLIF(n.v, 'null'::jsonb) AS n
			FROM o FULL JOIN n ON o.k = n.k
			ORDER BY coalesce(o.k, n.k)
		LOOP
			IF r.o IS NOT DISTINCT FROM r.n THEN
				CONTINUE;
			END IF;
			v_child := p_path || '[' || r.name || ']';
			v_side := coalesce(r.o, r.n);
			-- An entry made or deleted whole, with an id of its own, is one line: its id, type and name.
			IF (r.o IS NULL OR r.n IS NULL) AND jsonb_typeof(v_side) = 'object' AND v_side ->> 'id' IS NOT NULL THEN
				path := v_child;
				entry := jsonb_build_object(
					CASE WHEN r.o IS NULL THEN 'new' ELSE 'old' END,
					jsonb_strip_nulls(jsonb_build_object('id', v_side -> 'id', 'type', v_side -> 'type', 'name', v_side -> 'name'))
				);
				RETURN NEXT;
			ELSE
				RETURN QUERY SELECT * FROM setting_changes_walk(v_child, p_key, r.o, r.n);
			END IF;
		END LOOP;
	ELSE
		path := p_path;
		entry := setting_changes_entry(p_key, v_old, v_new);
		RETURN NEXT;
	END IF;
END
$$`,
	`CREATE OR REPLACE FUNCTION record_setting_change() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE
	v_kind text := nullif(current_setting('brg.who_kind', true), '');
	v_who text;
	v_name text;
	v_route text;
	v_request text;
	v_reason text;
	v_old jsonb;
	v_new jsonb;
	v_row jsonb;
	v_op text;
	v_changes jsonb := '{}'::jsonb;
	v_total integer := 0;
	v_which text;
	v_workspace text;
	v_state text;
	v_column text;
	r record;
	i integer;
BEGIN
	IF v_kind IS NULL OR v_kind NOT IN ('user', 'key', 'engine', 'migration') THEN
		v_kind := 'direct';
		v_who := session_user::text;
		v_name := session_user::text;
		v_route := '';
		v_request := '';
		v_reason := '';
	ELSE
		v_who := left(coalesce(current_setting('brg.who', true), ''), 100);
		v_name := left(coalesce(current_setting('brg.who_name', true), ''), 200);
		v_route := left(coalesce(current_setting('brg.route', true), ''), 200);
		v_request := left(coalesce(current_setting('brg.request_id', true), ''), 64);
		v_reason := left(coalesce(current_setting('brg.reason', true), ''), 500);
	END IF;

	BEGIN
		IF TG_OP = 'INSERT' THEN
			v_new := to_jsonb(NEW);
			v_row := v_new;
			v_op := 'made';
		ELSIF TG_OP = 'DELETE' THEN
			v_old := to_jsonb(OLD);
			v_row := v_old;
			v_op := 'deleted';
		ELSE
			v_old := to_jsonb(OLD);
			v_new := to_jsonb(NEW);
			v_row := v_new;
			v_op := 'changed';
		END IF;

		FOR i IN 2 .. TG_NARGS - 1 LOOP
			v_column := TG_ARGV[i];
			FOR r IN SELECT * FROM setting_changes_walk(v_column, v_column, v_old -> v_column, v_new -> v_column) LOOP
				v_total := v_total + 1;
				IF v_total <= {{MAX_FIELDS}} THEN
					v_changes := v_changes || jsonb_build_object(r.path, r.entry);
				END IF;
			END LOOP;
		END LOOP;

		-- A save that changed none of the fields (a step only moved on the canvas) is no change.
		IF TG_OP = 'UPDATE' AND v_total = 0 THEN
			RETURN NULL;
		END IF;
		-- A soft delete is a delete.
		IF TG_OP = 'UPDATE' AND (v_old -> 'deleted_at') = 'null'::jsonb AND coalesce(v_new -> 'deleted_at', 'null'::jsonb) <> 'null'::jsonb THEN
			v_op := 'deleted';
		END IF;

		SELECT string_agg(coalesce(v_row ->> c.name, ''), ':' ORDER BY c.ord) INTO v_which
		FROM unnest(string_to_array(TG_ARGV[0], ',')) WITH ORDINALITY AS c(name, ord);
		v_workspace := coalesce(
			nullif(CASE WHEN TG_ARGV[1] <> '' THEN v_row ->> TG_ARGV[1] END, ''),
			nullif(current_setting('brg.workspace_id', true), ''),
			'');

		INSERT INTO setting_changes (workspace_id, what, which, operation, changes, fields_total, who, who_name, who_kind, route, request_id, reason)
		VALUES (v_workspace, TG_TABLE_NAME, v_which, v_op, v_changes, v_total, v_who, v_name, v_kind, v_route, v_request, v_reason);
	EXCEPTION WHEN OTHERS THEN
		GET STACKED DIAGNOSTICS v_state = RETURNED_SQLSTATE;
		IF v_kind IN ('engine', 'migration') THEN
			-- The engine's own safety actions and the migrations go through; the failure is counted where the server can see it.
			BEGIN
				INSERT INTO setting_change_failures (table_name, failures, last_failed_at, last_sqlstate)
				VALUES (TG_TABLE_NAME, 1, now(), v_state)
				ON CONFLICT (table_name) DO UPDATE
				SET failures = setting_change_failures.failures + 1, last_failed_at = now(), last_sqlstate = EXCLUDED.last_sqlstate;
			EXCEPTION WHEN OTHERS THEN
				RAISE WARNING 'The change of % was not recorded in setting_changes (SQLSTATE %), and the count of failures could not be written either; the change goes through.', TG_TABLE_NAME, v_state;
			END;
			RETURN NULL;
		END IF;
		RAISE EXCEPTION 'The change was not saved: it could not be recorded in setting_changes (table %, SQLSTATE %). Nothing was changed.', TG_TABLE_NAME, v_state
			USING ERRCODE = 'BRG01', HINT = 'The record of changes is broken; ask whoever runs the server.';
	END;
	RETURN NULL;
END
$$`,
}
