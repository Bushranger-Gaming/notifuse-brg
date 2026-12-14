package schema

// The functions of the record of changes (docs/setting-changes.md). One text for the system database and for every workspace database;
// {{...}} are the limits, the names and the lists of columns, filled in from the constants and the lists of setting_changes.go when the text
// is used, so the Go code, its tests and the database share one list.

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
	// A field whose name says it may hold a secret: never recorded with a value.
	`CREATE OR REPLACE FUNCTION setting_changes_hidden_key(p_key text) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(p_key, '') ~* '({{SECRET_NAMES}})'
$$`,
	// The free texts of broadcasts and flows (a subject, a body, a message), and the reason of a pause: never the text, only that it changed.
	`CREATE OR REPLACE FUNCTION setting_changes_free_text(p_path text, p_key text) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT p_path ~ '^({{FREE_TEXT_WHOLE}})$'
		OR (p_path ~ '^({{FREE_TEXT_COLUMNS}})([.\[]|$)' AND coalesce(p_key, '') ~* '({{FREE_TEXT_NAMES}})')
$$`,
	// One text. An address (a text that is one address and nothing else) is kept as its scheme and host: a path can hold a token. Any other
	// text with "://" in it, and any text with an email address in it, is not kept, but a sender's or reply address in the integrations.
	`CREATE OR REPLACE FUNCTION setting_changes_text(p_path text, p_text text) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	v_scheme text;
	v_authority text;
BEGIN
	IF p_text ~ '://' THEN
		IF p_text ~ '^[A-Za-z][A-Za-z0-9+.-]*://[^\s/?#]+([/?#]\S*)?$' THEN
			v_scheme := (regexp_match(p_text, '^([A-Za-z][A-Za-z0-9+.-]*)://'))[1];
			v_authority := (regexp_match(p_text, '^[A-Za-z][A-Za-z0-9+.-]*://([^\s/?#]+)'))[1];
			v_authority := regexp_replace(v_authority, '^.*@', '');
			RETURN to_jsonb(v_scheme || '://' || v_authority || CASE WHEN p_text ~ '^[A-Za-z][A-Za-z0-9+.-]*://[^\s/?#]+$' THEN '' ELSE '/...' END);
		END IF;
		RETURN '{"changed": true}'::jsonb;
	END IF;
	IF p_text ~ '[^\s@]@[^\s@]' THEN
		IF p_path ~ '{{SENDER_PATH}}' THEN
			RETURN to_jsonb(p_text);
		END IF;
		RETURN '{"changed": true}'::jsonb;
	END IF;
	RETURN to_jsonb(p_text);
END
$$`,
	// A value as it may be stored: the text cleaned, a list of plain values cleaned one by one. An object, and a list with anything but plain
	// values in it, is never stored: {"changed": true}.
	`CREATE OR REPLACE FUNCTION setting_changes_value(p_path text, p_value jsonb) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	v_type text := jsonb_typeof(p_value);
	v_items jsonb;
	v_hidden boolean;
BEGIN
	IF p_value IS NULL THEN
		RETURN NULL;
	ELSIF v_type = 'string' THEN
		RETURN setting_changes_text(p_path, p_value #>> '{}');
	ELSIF v_type = 'object' THEN
		RETURN '{"changed": true}'::jsonb;
	ELSIF v_type = 'array' THEN
		IF EXISTS (SELECT 1 FROM jsonb_array_elements(p_value) AS e WHERE jsonb_typeof(e) IN ('object', 'array')) THEN
			RETURN '{"changed": true}'::jsonb;
		END IF;
		SELECT coalesce(jsonb_agg(s.x ORDER BY s.ord), '[]'::jsonb), coalesce(bool_or(jsonb_typeof(s.x) = 'object'), false)
		INTO v_items, v_hidden
		FROM (
			SELECT CASE WHEN jsonb_typeof(t.e) = 'string' THEN setting_changes_text(p_path, t.e #>> '{}') ELSE t.e END AS x, t.ord
			FROM jsonb_array_elements(p_value) WITH ORDINALITY AS t(e, ord)
		) AS s;
		IF v_hidden THEN
			RETURN '{"changed": true}'::jsonb;
		END IF;
		RETURN v_items;
	END IF;
	RETURN p_value;
END
$$`,
	// A plain value (a text, a number, a flag) kept, or nothing: for the id, the type and the name of an entry made or deleted whole.
	`CREATE OR REPLACE FUNCTION setting_changes_plain(p_path text, p_value jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $$
	SELECT CASE WHEN jsonb_typeof(p_value) IN ('string', 'number', 'boolean') AND jsonb_typeof(setting_changes_value(p_path, p_value)) <> 'object'
		THEN setting_changes_value(p_path, p_value) END
$$`,
	`CREATE OR REPLACE FUNCTION setting_changes_entry(p_path text, p_key text, p_old jsonb, p_new jsonb) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	v_old jsonb;
	v_new jsonb;
	v_entry jsonb := '{}'::jsonb;
	v_length integer;
BEGIN
	IF setting_changes_hidden_key(p_key) THEN
		RETURN '{"changed": true}'::jsonb;
	END IF;
	IF setting_changes_free_text(p_path, p_key) THEN
		RETURN jsonb_strip_nulls(jsonb_build_object(
			'changed', true,
			'old_length', CASE WHEN jsonb_typeof(p_old) = 'string' THEN char_length(p_old #>> '{}') WHEN p_old IS NOT NULL THEN char_length(p_old::text) END,
			'new_length', CASE WHEN jsonb_typeof(p_new) = 'string' THEN char_length(p_new #>> '{}') WHEN p_new IS NOT NULL THEN char_length(p_new::text) END));
	END IF;
	v_old := setting_changes_value(p_path, p_old);
	v_new := setting_changes_value(p_path, p_new);
	IF jsonb_typeof(v_old) = 'object' OR jsonb_typeof(v_new) = 'object' THEN
		RETURN '{"changed": true}'::jsonb;
	END IF;
	-- Two values that differ and are the same once cleaned: the row says that it changed, and no more.
	IF v_old IS NOT NULL AND v_new IS NOT NULL AND v_old = v_new THEN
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
	// An entry made or deleted whole: its id, type and name, where they are plain values, cleaned like every value.
	`CREATE OR REPLACE FUNCTION setting_changes_summary(p_path text, p_entry jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $$
	SELECT jsonb_strip_nulls(jsonb_build_object(
		'id', setting_changes_plain(p_path || '.id', p_entry -> 'id'),
		'type', setting_changes_plain(p_path || '.type', p_entry -> 'type'),
		'name', setting_changes_plain(p_path || '.name', p_entry -> 'name')))
$$`,
	// A list is matched by id only when every entry on both sides has one and none comes twice.
	`CREATE OR REPLACE FUNCTION setting_changes_ids_ok(p_list jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(bool_and(coalesce(jsonb_typeof(e) = 'object' AND jsonb_typeof(e -> 'id') IN ('string', 'number'), false)), true)
		AND count(*) = count(DISTINCT e ->> 'id')
	FROM jsonb_array_elements(coalesce(p_list, '[]'::jsonb)) AS e
$$`,
	`CREATE OR REPLACE FUNCTION setting_changes_entries(p_list jsonb, p_by_id boolean) RETURNS TABLE(k text, v jsonb, ord bigint)
LANGUAGE sql IMMUTABLE AS $$
	SELECT CASE WHEN p_by_id THEN t.e ->> 'id' ELSE '#' || (t.ord - 1) END, t.e, t.ord
	FROM jsonb_array_elements(coalesce(p_list, '[]'::jsonb)) WITH ORDINALITY AS t(e, ord)
$$`,
	// The walk: what differs between two documents, field by field. Below a depth of {{MAX_DEPTH}} a document is "changed" and no more, and the
	// walk stops when p_budget rows are made, so a document that changes in thousands of places costs as much as one that changes in 200.
	`CREATE OR REPLACE FUNCTION setting_changes_walk(p_path text, p_key text, p_old jsonb, p_new jsonb, p_depth integer, p_budget integer, p_skip text[])
RETURNS TABLE(path text, entry jsonb)
LANGUAGE plpgsql AS $$
DECLARE
	v_old jsonb := NULLIF(p_old, 'null'::jsonb);
	v_new jsonb := NULLIF(p_new, 'null'::jsonb);
	v_old_type text;
	v_new_type text;
	v_child text;
	v_side jsonb;
	v_emitted integer := 0;
	v_by_id boolean;
	v_common_old text[];
	v_common_new text[];
	r record;
	c record;
BEGIN
	IF v_old IS NOT DISTINCT FROM v_new OR p_budget <= 0 THEN
		RETURN;
	END IF;
	v_old_type := jsonb_typeof(v_old);
	v_new_type := jsonb_typeof(v_new);

	IF p_depth > {{MAX_DEPTH}} AND (v_old_type IN ('object', 'array') OR v_new_type IN ('object', 'array')) THEN
		path := p_path;
		entry := '{"changed": true}'::jsonb;
		RETURN NEXT;
		RETURN;
	END IF;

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
			-- A step moved on the canvas, or stamped again, is no change of a setting, and nor is an integration's own time stamp.
			IF (left(p_path, 5) = 'nodes' AND r.name IN ('position', 'created_at'))
				OR (p_path ~ '^integrations\[[^\]]*\]$' AND r.name IN ('created_at', 'updated_at')) THEN
				CONTINUE;
			END IF;
			v_child := CASE WHEN p_path = '' THEN r.name ELSE p_path || '.' || r.name END;
			-- What the server fetched is no setting.
			IF EXISTS (SELECT 1 FROM unnest(p_skip) AS s WHERE v_child = s OR v_child LIKE s || '.%') THEN
				CONTINUE;
			END IF;
			IF setting_changes_hidden_key(r.name) THEN
				path := v_child;
				entry := '{"changed": true}'::jsonb;
				RETURN NEXT;
				v_emitted := v_emitted + 1;
			ELSE
				FOR c IN SELECT * FROM setting_changes_walk(v_child, r.name, r.o, r.n, p_depth + 1, p_budget - v_emitted, p_skip) LOOP
					path := c.path;
					entry := c.entry;
					RETURN NEXT;
					v_emitted := v_emitted + 1;
				END LOOP;
			END IF;
			IF v_emitted >= p_budget THEN
				RETURN;
			END IF;
		END LOOP;
	ELSIF coalesce(v_old_type, 'array') = 'array' AND coalesce(v_new_type, 'array') = 'array'
		AND (
			EXISTS (SELECT 1 FROM jsonb_array_elements(coalesce(v_old, '[]'::jsonb)) AS e WHERE jsonb_typeof(e) = 'object')
			OR EXISTS (SELECT 1 FROM jsonb_array_elements(coalesce(v_new, '[]'::jsonb)) AS e WHERE jsonb_typeof(e) = 'object')
		) THEN
		v_by_id := setting_changes_ids_ok(v_old) AND setting_changes_ids_ok(v_new);
		IF v_by_id THEN
			-- The entries that are on both sides keep their order, or the line says the order changed (the first sender counts as the default one).
			SELECT coalesce(array_agg(o.k ORDER BY o.ord) FILTER (WHERE o.k IS NOT NULL AND n.k IS NOT NULL), '{}'::text[]),
				coalesce(array_agg(n.k ORDER BY n.ord) FILTER (WHERE o.k IS NOT NULL AND n.k IS NOT NULL), '{}'::text[])
			INTO v_common_old, v_common_new
			FROM setting_changes_entries(v_old, true) AS o FULL JOIN setting_changes_entries(v_new, true) AS n ON o.k = n.k;
			IF v_common_old <> v_common_new THEN
				path := p_path || '[]';
				entry := jsonb_build_object(
					'old', (SELECT coalesce(jsonb_agg(coalesce(setting_changes_plain(p_path || '[]', to_jsonb(o.k)), '"?"'::jsonb) ORDER BY o.ord), '[]'::jsonb) FROM setting_changes_entries(v_old, true) AS o),
					'new', (SELECT coalesce(jsonb_agg(coalesce(setting_changes_plain(p_path || '[]', to_jsonb(n.k)), '"?"'::jsonb) ORDER BY n.ord), '[]'::jsonb) FROM setting_changes_entries(v_new, true) AS n));
				RETURN NEXT;
				v_emitted := v_emitted + 1;
			END IF;
		END IF;
		FOR r IN
			SELECT coalesce(o.k, n.k) AS name, NULLIF(o.v, 'null'::jsonb) AS o, NULLIF(n.v, 'null'::jsonb) AS n
			FROM setting_changes_entries(v_old, v_by_id) AS o FULL JOIN setting_changes_entries(v_new, v_by_id) AS n ON o.k = n.k
			ORDER BY coalesce(o.k, n.k)
		LOOP
			IF v_emitted >= p_budget THEN
				RETURN;
			END IF;
			IF r.o IS NOT DISTINCT FROM r.n THEN
				CONTINUE;
			END IF;
			v_child := p_path || '[' || r.name || ']';
			v_side := coalesce(r.o, r.n);
			-- An entry made or deleted whole, with an id of its own, is one line: its id, type and name.
			IF (r.o IS NULL OR r.n IS NULL) AND jsonb_typeof(v_side) = 'object' AND v_side ->> 'id' IS NOT NULL THEN
				path := v_child;
				entry := jsonb_build_object(CASE WHEN r.o IS NULL THEN 'new' ELSE 'old' END, setting_changes_summary(v_child, v_side));
				RETURN NEXT;
				v_emitted := v_emitted + 1;
			ELSE
				FOR c IN SELECT * FROM setting_changes_walk(v_child, p_key, r.o, r.n, p_depth + 1, p_budget - v_emitted, p_skip) LOOP
					path := c.path;
					entry := c.entry;
					RETURN NEXT;
					v_emitted := v_emitted + 1;
				END LOOP;
			END IF;
		END LOOP;
	ELSE
		path := p_path;
		entry := setting_changes_entry(p_path, p_key, v_old, v_new);
		RETURN NEXT;
	END IF;
END
$$`,
	// A number lowered: the new one is lower than the old one and not under p_min. The numbers of an integration are lowered only to 1 or more,
	// because the sending reads 0 as "no limit", which is a raise; a sender domain's daily limit is lowered down to 0, which stops it.
	`CREATE OR REPLACE FUNCTION setting_change_lowered(p_old jsonb, p_new jsonb, p_min numeric) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(jsonb_typeof(p_old) = 'number' AND jsonb_typeof(p_new) = 'number'
		AND (p_new #>> '{}')::numeric < (p_old #>> '{}')::numeric AND (p_new #>> '{}')::numeric >= p_min, false)
$$`,
	// The destination slowdowns of an integration, as the list of the new row stands to the old: every old entry is still there, with the same or
	// a lower factor and not ending sooner, and every other entry is a new slowdown under 1.
	`CREATE OR REPLACE FUNCTION setting_change_brakes(p_old jsonb, p_new jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	WITH o AS (SELECT e FROM jsonb_array_elements(coalesce(p_old, '[]'::jsonb)) AS e),
		n AS (SELECT e FROM jsonb_array_elements(coalesce(p_new, '[]'::jsonb)) AS e)
	SELECT NOT EXISTS (
			SELECT 1 FROM o WHERE NOT EXISTS (
				SELECT 1 FROM n WHERE n.e ->> 'group' = o.e ->> 'group'
					AND ((n.e ->> 'factor')::numeric < (o.e ->> 'factor')::numeric
						OR ((n.e ->> 'factor')::numeric = (o.e ->> 'factor')::numeric AND (n.e ->> 'until')::timestamptz >= (o.e ->> 'until')::timestamptz))))
		AND NOT EXISTS (
			SELECT 1 FROM n WHERE NOT EXISTS (SELECT 1 FROM o WHERE o.e ->> 'group' = n.e ->> 'group')
				AND NOT ((n.e ->> 'factor')::numeric < 1))
$$`,
	// Whether a change of a row only stops something, decided from the two whole rows and nothing else: the fields of a stop have the stopping
	// value, the fields that go with it may change, what changes by itself may change, and no other field differs. The closed list is here and
	// nowhere else. It is asked only when the record cannot be written; a function that fails here is a refusal.
	`CREATE OR REPLACE FUNCTION setting_change_only_stops(p_table text, p_old jsonb, p_new jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	v_ignored text[];
	v_paths text[];
	v_skipped text;
	v_old jsonb;
	v_new jsonb;
	v_o jsonb;
	v_n jsonb;
	v_stopped boolean := false;
	v_group text;
	v_length integer;
	i integer;
BEGIN
	IF p_old IS NULL OR p_new IS NULL THEN
		RETURN false;
	END IF;
	v_ignored := CASE p_table
		WHEN 'workspaces' THEN {{NOT_RECORDED:workspaces}}
		WHEN 'sender_domains' THEN {{NOT_RECORDED:sender_domains}}
		WHEN 'automations' THEN {{NOT_RECORDED:automations}}
		WHEN 'broadcasts' THEN {{NOT_RECORDED:broadcasts}}
	END;
	IF v_ignored IS NULL THEN
		RETURN false;
	END IF;
	v_old := p_old - v_ignored;
	v_new := p_new - v_ignored;
	-- what changes by itself inside a recorded document is left out of the comparison as well
	v_paths := CASE p_table
		WHEN 'workspaces' THEN {{NOT_RECORDED_PATHS:workspaces}}
		WHEN 'sender_domains' THEN {{NOT_RECORDED_PATHS:sender_domains}}
		WHEN 'automations' THEN {{NOT_RECORDED_PATHS:automations}}
		WHEN 'broadcasts' THEN {{NOT_RECORDED_PATHS:broadcasts}}
	END;
	FOREACH v_skipped IN ARRAY v_paths LOOP
		v_old := v_old #- string_to_array(v_skipped, '.');
		v_new := v_new #- string_to_array(v_skipped, '.');
	END LOOP;

	IF p_table = 'workspaces' THEN
		-- the pause of all marketing, switched on (its time, who and why go with it)
		IF coalesce((v_new #>> '{settings,sending_rules,marketing_pause,on}')::boolean, false)
			AND NOT coalesce((v_old #>> '{settings,sending_rules,marketing_pause,on}')::boolean, false) THEN
			v_old := v_old #- '{settings,sending_rules,marketing_pause}';
			v_new := v_new #- '{settings,sending_rules,marketing_pause}';
			-- a workspace that never saved its rules gets a sending_rules with this one key
			IF v_old #> '{settings,sending_rules}' = '{}'::jsonb THEN v_old := v_old #- '{settings,sending_rules}'; END IF;
			IF v_new #> '{settings,sending_rules}' = '{}'::jsonb THEN v_new := v_new #- '{settings,sending_rules}'; END IF;
			v_stopped := true;
		END IF;
		-- an integration: its sending switched off, its limit per minute or its throttle's numbers lowered, a destination slowed
		IF jsonb_typeof(v_old -> 'integrations') = 'array' AND jsonb_typeof(v_new -> 'integrations') = 'array'
			AND jsonb_array_length(v_old -> 'integrations') = jsonb_array_length(v_new -> 'integrations') THEN
			FOR i IN 0 .. jsonb_array_length(v_old -> 'integrations') - 1 LOOP
				v_o := v_old -> 'integrations' -> i;
				v_n := v_new -> 'integrations' -> i;
				IF v_o IS NOT DISTINCT FROM v_n THEN
					CONTINUE;
				END IF;
				IF v_o ->> 'id' IS DISTINCT FROM v_n ->> 'id' THEN
					RETURN false;
				END IF;
				IF coalesce((v_o ->> 'enabled')::boolean, true) AND (v_n ->> 'enabled') = 'false' THEN
					v_o := v_o - ARRAY['enabled', 'disabled_reason', 'disabled_at', 'disabled_by', 'updated_at'];
					v_n := v_n - ARRAY['enabled', 'disabled_reason', 'disabled_at', 'disabled_by', 'updated_at'];
					v_stopped := true;
				END IF;
				IF setting_change_lowered(v_o #> '{email_provider,rate_limit_per_minute}', v_n #> '{email_provider,rate_limit_per_minute}', 1) THEN
					v_o := v_o #- '{email_provider,rate_limit_per_minute}';
					v_n := v_n #- '{email_provider,rate_limit_per_minute}';
					v_stopped := true;
				END IF;
				IF setting_change_lowered(v_o #> '{email_provider,throttle,max_per_window}', v_n #> '{email_provider,throttle,max_per_window}', 1) THEN
					v_o := v_o #- '{email_provider,throttle,max_per_window}';
					v_n := v_n #- '{email_provider,throttle,max_per_window}';
					v_stopped := true;
				END IF;
				IF jsonb_typeof(v_n #> '{email_provider,throttle,group_limits}') = 'object' THEN
					FOR v_group IN SELECT jsonb_object_keys(v_n #> '{email_provider,throttle,group_limits}') LOOP
						IF setting_change_lowered(v_o #> ARRAY['email_provider', 'throttle', 'group_limits', v_group], v_n #> ARRAY['email_provider', 'throttle', 'group_limits', v_group], 1) THEN
							v_o := v_o #- ARRAY['email_provider', 'throttle', 'group_limits', v_group];
							v_n := v_n #- ARRAY['email_provider', 'throttle', 'group_limits', v_group];
							v_stopped := true;
						END IF;
					END LOOP;
				END IF;
				IF (v_o #> '{email_provider,destination_slowdowns}') IS DISTINCT FROM (v_n #> '{email_provider,destination_slowdowns}')
					AND setting_change_brakes(v_o #> '{email_provider,destination_slowdowns}', v_n #> '{email_provider,destination_slowdowns}') THEN
					v_o := v_o #- '{email_provider,destination_slowdowns}';
					v_n := v_n #- '{email_provider,destination_slowdowns}';
					v_stopped := true;
				END IF;
				v_old := jsonb_set(v_old, ARRAY['integrations', i::text], v_o);
				v_new := jsonb_set(v_new, ARRAY['integrations', i::text], v_n);
			END LOOP;
		END IF;
	ELSIF p_table = 'broadcasts' THEN
		-- paused or cancelled (a cancelled one stays cancelled), with the reason
		IF (v_new ->> 'status') IN ('paused', 'cancelled') AND (v_old ->> 'status') IS DISTINCT FROM (v_new ->> 'status') AND (v_old ->> 'status') IS DISTINCT FROM 'cancelled' THEN
			v_old := v_old - ARRAY['status', 'pause_reason'];
			v_new := v_new - ARRAY['status', 'pause_reason'];
			v_stopped := true;
		END IF;
	ELSIF p_table = 'automations' THEN
		IF (v_new ->> 'status') = 'paused' AND (v_old ->> 'status') IS DISTINCT FROM 'paused' THEN
			v_old := v_old - 'status';
			v_new := v_new - 'status';
			v_stopped := true;
		END IF;
	ELSIF p_table = 'sender_domains' THEN
		-- held, with its reason and who
		IF (v_old ->> 'state') = 'active' AND (v_new ->> 'state') IN ('held_gate', 'held_blocklist', 'held_manual') THEN
			v_old := v_old - ARRAY['state', 'state_reason', 'state_by'];
			v_new := v_new - ARRAY['state', 'state_reason', 'state_by'];
			v_stopped := true;
		END IF;
		-- the growth hold, switched on
		IF NOT coalesce((v_old ->> 'warmup_hold')::boolean, false) AND coalesce((v_new ->> 'warmup_hold')::boolean, false) THEN
			v_old := v_old - 'warmup_hold';
			v_new := v_new - 'warmup_hold';
			v_stopped := true;
		END IF;
		-- the daily limit, lowered
		IF setting_change_lowered(v_old -> 'daily_cap', v_new -> 'daily_cap', 0) THEN
			v_old := v_old - 'daily_cap';
			v_new := v_new - 'daily_cap';
			v_stopped := true;
		END IF;
	END IF;
	RETURN v_stopped AND v_old = v_new;
END
$$`,
	`CREATE OR REPLACE FUNCTION record_setting_change() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp SET lock_timeout = '{{LOCK_TIMEOUT}}' AS $$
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
	v_arg text;
	v_columns text[] := '{}';
	v_skip text[] := '{}';
	v_goes_on boolean;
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
	SELECT string_agg(coalesce(v_row ->> c.name, ''), ':' ORDER BY c.ord) INTO v_which
	FROM unnest(string_to_array(TG_ARGV[0], ',')) WITH ORDINALITY AS c(name, ord);

	BEGIN
		FOR i IN 2 .. TG_NARGS - 1 LOOP
			v_arg := TG_ARGV[i];
			IF left(v_arg, 1) = '-' THEN
				v_skip := v_skip || substr(v_arg, 2);
			ELSE
				v_columns := v_columns || v_arg;
			END IF;
		END LOOP;

		FOREACH v_column IN ARRAY v_columns LOOP
			EXIT WHEN v_total > {{MAX_FIELDS}};
			FOR r IN SELECT * FROM setting_changes_walk(v_column, v_column, v_old -> v_column, v_new -> v_column, 0, {{MAX_FIELDS}} + 1 - v_total, v_skip) LOOP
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

		v_workspace := coalesce(
			nullif(CASE WHEN TG_ARGV[1] <> '' THEN v_row ->> TG_ARGV[1] END, ''),
			nullif(current_setting('brg.workspace_id', true), ''),
			'');

		INSERT INTO setting_changes (workspace_id, what, which, operation, changes, fields_total, who, who_name, who_kind, route, request_id, reason)
		VALUES (v_workspace, TG_TABLE_NAME, v_which, v_op, v_changes, v_total, v_who, v_name, v_kind, v_route, v_request, v_reason);
	EXCEPTION WHEN OTHERS THEN
		GET STACKED DIAGNOSTICS v_state = RETURNED_SQLSTATE;
		-- The engine's own safety actions and the migrations go through. So does a change that only stops something, whoever makes it: a stop
		-- never depends on the record being healthy. What decides it is the change itself, and a function that fails is a refusal.
		v_goes_on := v_kind IN ('engine', 'migration');
		IF NOT v_goes_on AND TG_OP = 'UPDATE' THEN
			BEGIN
				v_goes_on := setting_change_only_stops(TG_TABLE_NAME, v_old, v_new);
			EXCEPTION WHEN OTHERS THEN
				v_goes_on := false;
			END;
		END IF;
		IF coalesce(v_goes_on, false) THEN
			-- The failure is counted where the server can see it, with who and which (ids only: no name and no address).
			BEGIN
				INSERT INTO setting_change_failures (table_name, failures, last_failed_at, last_sqlstate, last_who_kind, last_who, last_which)
				VALUES (TG_TABLE_NAME, 1, now(), v_state, v_kind, left(v_who, 100), left(v_which, 200))
				ON CONFLICT (table_name) DO UPDATE
				SET failures = setting_change_failures.failures + 1, last_failed_at = now(), last_sqlstate = EXCLUDED.last_sqlstate,
					last_who_kind = EXCLUDED.last_who_kind, last_who = EXCLUDED.last_who, last_which = EXCLUDED.last_which;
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
