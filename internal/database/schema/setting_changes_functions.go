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
	IF p_days IS NULL OR p_days < {{MIN_KEEP_DAYS}} THEN
		RAISE EXCEPTION 'clean_setting_changes needs a number of days of at least {{MIN_KEEP_DAYS}}';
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
		OR (p_key = 'reason' AND p_path !~ '{{REASON_PATHS}}')
$$`,
	// Whether a value holds a text: a string, or a list with one in it.
	`CREATE OR REPLACE FUNCTION setting_changes_has_text(p_value jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT CASE jsonb_typeof(p_value)
		WHEN 'string' THEN true
		WHEN 'array' THEN EXISTS (SELECT 1 FROM jsonb_array_elements(p_value) AS e WHERE jsonb_typeof(e) = 'string')
		ELSE false END
$$`,
	// Whether a field may hold what a person typed, so that it is recorded as a length and never as its text. The rule is the one of
	// SettingChangeReadableNames: a string is kept only at a known setting field, at a reason's path and at a sender's own address, and when it is
	// short; every other string is a length. The names of a person, and the values a condition compares a contact's data with, are a length
	// whatever their type. A number and a flag keep their values.
	`CREATE OR REPLACE FUNCTION setting_changes_personal(p_path text, p_key text, p_old jsonb, p_new jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(p_key, '') ~ '^({{PERSONAL_NAMES}})$'
		OR (p_path ~ '(^|[.\]])conditions([.\[]|$)' AND coalesce(p_key, '') ~ '^({{CONDITION_VALUE_NAMES}})$')
		OR ((setting_changes_has_text(p_old) OR setting_changes_has_text(p_new))
			AND NOT (coalesce(p_key, '') ~ '^({{READABLE_NAMES}})$' OR p_path ~ '{{REASON_PATHS}}' OR p_path ~ '{{SENDER_PATH}}'))
		OR (jsonb_typeof(p_old) = 'string' AND char_length(p_old #>> '{}') > {{MAX_PLAIN_CHARS}} AND NOT (p_path ~ '{{REASON_PATHS}}'))
		OR (jsonb_typeof(p_new) = 'string' AND char_length(p_new #>> '{}') > {{MAX_PLAIN_CHARS}} AND NOT (p_path ~ '{{REASON_PATHS}}'))
$$`,
	// What is recorded of a text that is not recorded: that it changed, and how long it was and is.
	`CREATE OR REPLACE FUNCTION setting_changes_length_entry(p_old jsonb, p_new jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $$
	SELECT jsonb_strip_nulls(jsonb_build_object(
		'changed', true,
		'old_length', CASE WHEN jsonb_typeof(p_old) = 'string' THEN char_length(p_old #>> '{}') WHEN p_old IS NOT NULL THEN char_length(p_old::text) END,
		'new_length', CASE WHEN jsonb_typeof(p_new) = 'string' THEN char_length(p_new #>> '{}') WHEN p_new IS NOT NULL THEN char_length(p_new::text) END))
$$`,
	// A text as it may be stored where it is kept as a text at all (the reasons of a pause, a hold or a switch off, and the columns that say who and
	// how): a link is cut to its scheme and host, or is "[link]" when its authority is not one we trust (a backslash, a character a host does not
	// have), and an email address is "[address]". The chr(1) holds the "://" of a link already cut while the rest is looked at. An address with a
	// quoted local part goes first, whole: what is between its quotes can look like a link ("a=//host/p"@example.test) and must not be cut as one.
	`CREATE OR REPLACE FUNCTION setting_changes_clean_text(p_text text) RETURNS text
LANGUAGE sql IMMUTABLE AS $$
	SELECT replace(
		regexp_replace(
			regexp_replace(
				regexp_replace(
					regexp_replace(
						regexp_replace(replace(coalesce(p_text, ''), chr(1), ''),
							'"([^"\\]|\\.)*"@[^\s@<>"'',;()\[\]]+', '[address]', 'g'),
						'([A-Za-z][A-Za-z0-9+.-]*)://(?:[^\s/?#@\\]*@)?([A-Za-z0-9.-]+)(?::[0-9]+)?(?:[/?#][^\s]*)?(?=\s|$)', '\1' || chr(1) || '\2', 'g'),
						'[A-Za-z][A-Za-z0-9+.-]*://[^\s]*', '[link]', 'g'),
					'(^|\W)//[^\s]+', '\1[link]', 'g'),
				'[^\s@<>"'',;()\[\]]+@[^\s@<>"'',;()\[\]]+', '[address]', 'g'),
		chr(1), '://')
$$`,
	// One text. An address (a text that is one address and nothing else) is kept as its scheme and host: a path can hold a token. A backslash in
	// its authority, or a character a host does not have, makes it "changed". Any other text with "://" in it, and any text with an email address
	// in it, is not kept, but a sender's or reply address in the integrations when the whole value is one address, and a reason at the few paths
	// of a reason (SettingChangeReasonPaths), which is kept cleaned of both.
	`CREATE OR REPLACE FUNCTION setting_changes_text(p_path text, p_text text) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	v_scheme text;
	v_authority text;
	v_host text;
BEGIN
	IF p_path ~ '{{REASON_PATHS}}' THEN
		RETURN to_jsonb(setting_changes_clean_text(p_text));
	END IF;
	IF p_text ~ '://' THEN
		IF p_text ~ '^[A-Za-z][A-Za-z0-9+.-]*://[^\s/?#]+([/?#]\S*)?$' THEN
			v_scheme := (regexp_match(p_text, '^([A-Za-z][A-Za-z0-9+.-]*)://'))[1];
			v_authority := (regexp_match(p_text, '^[A-Za-z][A-Za-z0-9+.-]*://([^\s/?#]+)'))[1];
			IF position(chr(92) in v_authority) > 0 THEN
				RETURN '{"changed": true}'::jsonb;
			END IF;
			v_host := regexp_replace(regexp_replace(v_authority, '^.*@', ''), ':[0-9]*$', '');
			IF v_host !~ '^[A-Za-z0-9.-]+$' THEN
				RETURN '{"changed": true}'::jsonb;
			END IF;
			RETURN to_jsonb(v_scheme || '://' || v_host || CASE WHEN p_text ~ '^[A-Za-z][A-Za-z0-9+.-]*://[^\s/?#]+$' THEN '' ELSE '/...' END);
		END IF;
		RETURN '{"changed": true}'::jsonb;
	END IF;
	IF p_text ~ '[^\s@]@[^\s@]' THEN
		IF p_path ~ '{{SENDER_PATH}}' AND p_text ~ '^[A-Za-z0-9.!#$%&''*+=?^_{|}~-]+@[A-Za-z0-9.-]+$' THEN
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
	IF setting_changes_free_text(p_path, p_key) OR setting_changes_personal(p_path, p_key, p_old, p_new) THEN
		RETURN setting_changes_length_entry(p_old, p_new);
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
	// What may be written into a path: an object key or the id of a list entry. Anything else (an address, a link, a bracket that would make a
	// key look like a path) never is.
	`CREATE OR REPLACE FUNCTION setting_changes_segment_ok(p_text text) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(p_text ~ '{{SEGMENT_PATTERN}}' AND position('@' in p_text) = 0, false)
$$`,
	// An entry made or deleted whole: its id, type and name, where they are plain values, cleaned like every value.
	`CREATE OR REPLACE FUNCTION setting_changes_summary(p_path text, p_entry jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $$
	SELECT jsonb_strip_nulls(jsonb_build_object(
		'id', CASE WHEN setting_changes_segment_ok(p_entry ->> 'id') THEN setting_changes_plain(p_path || '.id', p_entry -> 'id') END,
		'type', setting_changes_plain(p_path || '.type', p_entry -> 'type'),
		'name', setting_changes_plain(p_path || '.name', p_entry -> 'name')))
$$`,
	// A list is matched by id only when every entry on both sides has one that may be written into a path, and none comes twice.
	`CREATE OR REPLACE FUNCTION setting_changes_ids_ok(p_list jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(bool_and(coalesce(jsonb_typeof(e) = 'object' AND jsonb_typeof(e -> 'id') IN ('string', 'number') AND setting_changes_segment_ok(e ->> 'id'), false)), true)
		AND count(*) = count(DISTINCT e ->> 'id')
	FROM jsonb_array_elements(coalesce(p_list, '[]'::jsonb)) AS e
$$`,
	`CREATE OR REPLACE FUNCTION setting_changes_entries(p_list jsonb, p_by_id boolean) RETURNS TABLE(k text, v jsonb, ord bigint)
LANGUAGE sql IMMUTABLE AS $$
	SELECT CASE WHEN p_by_id THEN t.e ->> 'id' ELSE '#' || (t.ord - 1) END, t.e, t.ord
	FROM jsonb_array_elements(coalesce(p_list, '[]'::jsonb)) WITH ORDINALITY AS t(e, ord)
$$`,
	// The walk: what differs between two documents, field by field. Below a depth of {{MAX_DEPTH}} whatever differs, a scalar as well as a
	// document, is "changed" and no more, and the walk stops when p_budget rows are made, so a document that changes in thousands of places costs
	// as much as one that changes in 200. An object key or a list id is written into a path only when it may be (setting_changes_segment_ok):
	// otherwise a list entry is named by its position, and the keys that may not are told by one "changed" at their parent. A dot inside a key is
	// written %2E, so no key can look like a path of the schema.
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
	v_unsafe boolean := false;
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

	IF p_depth > {{MAX_DEPTH}} THEN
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
			IF NOT setting_changes_segment_ok(r.name) THEN
				v_unsafe := true;
				CONTINUE;
			END IF;
			v_child := CASE WHEN p_path = '' THEN replace(r.name, '.', '%2E') ELSE p_path || '.' || replace(r.name, '.', '%2E') END;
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
		IF v_unsafe THEN
			path := p_path;
			entry := '{"changed": true}'::jsonb;
			RETURN NEXT;
		END IF;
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
		-- a column that is a text somebody typed as a whole (the name of a broadcast or a flow) is a length
		IF EXISTS (SELECT 1 FROM unnest(p_skip) AS s WHERE s = '!' || p_path) THEN
			entry := setting_changes_length_entry(v_old, v_new);
		ELSE
			entry := setting_changes_entry(p_path, p_key, v_old, v_new);
		END IF;
		RETURN NEXT;
	END IF;
END
$$`,
	// Whether the record can write now, asked before something is done that cannot be undone (the deletion of a workspace tears down its
	// integrations and its tasks first). A row is written and undone in a subtransaction of its own, so nothing stays but a number of the
	// sequence skipped. It waits for a lock as long as the trigger does.
	`CREATE OR REPLACE FUNCTION setting_changes_can_write() RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp SET lock_timeout = '{{LOCK_TIMEOUT}}' AS $$
BEGIN
	BEGIN
		INSERT INTO setting_changes (what, which, operation, who_kind) VALUES ('probe', '', 'probe', 'engine');
		RAISE EXCEPTION 'the probe is undone' USING ERRCODE = 'BRG02';
	EXCEPTION
		WHEN SQLSTATE 'BRG02' THEN
			RETURN true;
		WHEN OTHERS THEN
			RETURN false;
	END;
END
$$`,
	// A daily limit lowered: a number, lower than it was and not under p_min (a sender domain's daily limit may go down to 0, which stops it).
	`CREATE OR REPLACE FUNCTION setting_change_lowered(p_old jsonb, p_new jsonb, p_min numeric) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(jsonb_typeof(p_old) = 'number' AND jsonb_typeof(p_new) = 'number'
		AND (p_new #>> '{}')::numeric < (p_old #>> '{}')::numeric AND (p_new #>> '{}')::numeric >= p_min, false)
$$`,
	// A limit per minute lowered. The queue reads a limit that is not set (0, null or missing) as the default rate, so that is what the old
	// value is when it is not set: "lowered" is lower than that. The new number is 1 or more: 0 is not set, which is the default again.
	`CREATE OR REPLACE FUNCTION setting_change_limit_lowered(p_old jsonb, p_new jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
	SELECT coalesce(jsonb_typeof(p_new) = 'number' AND (p_new #>> '{}')::numeric >= 1 AND (p_new #>> '{}')::numeric < (
		CASE WHEN p_old IS NULL OR jsonb_typeof(p_old) = 'null' OR (jsonb_typeof(p_old) = 'number' AND (p_old #>> '{}')::numeric <= 0) THEN {{DEFAULT_RATE}}
			WHEN jsonb_typeof(p_old) = 'number' THEN (p_old #>> '{}')::numeric END), false)
$$`,
	// The destination slowdowns of an integration, as the list of the new row stands to the old, exactly. It is a stop only when: no group is on
	// either side twice; every entry that is new or changed has a number for a factor with 0 < factor < 1 (0 is not "send nothing": the sending
	// scales a limit by it and never goes under 1) and an until in the future; every old entry that is still in force is still there, with the
	// same or a lower factor and the same or a later until; an old entry that has expired may be gone (the save prunes them) or stay as it was.
	// The lists must differ. It reads now(), so it is STABLE.
	`CREATE OR REPLACE FUNCTION setting_change_slowdowns_stop(p_old jsonb, p_new jsonb) RETURNS boolean
LANGUAGE plpgsql STABLE AS $$
DECLARE
	v_now timestamptz := now();
	v_old jsonb := coalesce(p_old, '[]'::jsonb);
	v_new jsonb := coalesce(p_new, '[]'::jsonb);
	v_item jsonb;
	v_other jsonb;
BEGIN
	IF v_old = v_new OR jsonb_typeof(v_old) IS DISTINCT FROM 'array' OR jsonb_typeof(v_new) IS DISTINCT FROM 'array' THEN
		RETURN false;
	END IF;
	IF EXISTS (SELECT 1 FROM jsonb_array_elements(v_old) AS e WHERE jsonb_typeof(e) IS DISTINCT FROM 'object' OR jsonb_typeof(e -> 'group') IS DISTINCT FROM 'string')
		OR EXISTS (SELECT 1 FROM jsonb_array_elements(v_new) AS e WHERE jsonb_typeof(e) IS DISTINCT FROM 'object' OR jsonb_typeof(e -> 'group') IS DISTINCT FROM 'string') THEN
		RETURN false;
	END IF;
	IF (SELECT count(*) <> count(DISTINCT e ->> 'group') FROM jsonb_array_elements(v_old) AS e)
		OR (SELECT count(*) <> count(DISTINCT e ->> 'group') FROM jsonb_array_elements(v_new) AS e) THEN
		RETURN false;
	END IF;

	-- what is new or changed must be a real slowdown that is in force
	FOR v_item IN SELECT e FROM jsonb_array_elements(v_new) AS e LOOP
		SELECT o INTO v_other FROM jsonb_array_elements(v_old) AS o WHERE o ->> 'group' = v_item ->> 'group';
		IF v_other IS NOT DISTINCT FROM v_item THEN
			CONTINUE;
		END IF;
		IF jsonb_typeof(v_item -> 'factor') IS DISTINCT FROM 'number' OR (v_item ->> 'factor')::numeric <= 0 OR (v_item ->> 'factor')::numeric >= 1 THEN
			RETURN false;
		END IF;
		-- an end that Go can read back as a time (RFC 3339), that is finite, in the future and not further than the limit; the ranges are Go's
		-- (hours 00 to 23, never 24, which PostgreSQL reads as the next midnight and Go refuses), so the whole workspace row loads back
		IF jsonb_typeof(v_item -> 'until') IS DISTINCT FROM 'string'
			OR (v_item ->> 'until') !~ '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$' THEN
			RETURN false;
		END IF;
		IF NOT isfinite((v_item ->> 'until')::timestamptz) OR (v_item ->> 'until')::timestamptz <= v_now
			OR (v_item ->> 'until')::timestamptz > v_now + interval '{{SLOWDOWN_MAX_DAYS}} days' THEN
			RETURN false;
		END IF;
	END LOOP;

	-- what is in force must still be there, no weaker and no shorter
	FOR v_item IN SELECT e FROM jsonb_array_elements(v_old) AS e LOOP
		SELECT n INTO v_other FROM jsonb_array_elements(v_new) AS n WHERE n ->> 'group' = v_item ->> 'group';
		IF v_other IS NOT DISTINCT FROM v_item THEN
			CONTINUE;
		END IF;
		IF jsonb_typeof(v_item -> 'until') = 'string' AND (v_item ->> 'until')::timestamptz <= v_now THEN
			CONTINUE;
		END IF;
		IF v_other IS NULL OR jsonb_typeof(v_item -> 'factor') IS DISTINCT FROM 'number' OR jsonb_typeof(v_item -> 'until') IS DISTINCT FROM 'string' THEN
			RETURN false;
		END IF;
		IF (v_other ->> 'factor')::numeric > (v_item ->> 'factor')::numeric OR (v_other ->> 'until')::timestamptz < (v_item ->> 'until')::timestamptz THEN
			RETURN false;
		END IF;
	END LOOP;
	RETURN true;
END
$$`,
	// Whether a change of a row only stops something, decided from the two whole rows and nothing else. The closed list is here and nowhere else
	// (the table of what is a stop is above the lists of tables in setting_changes.go). It compares the two whole rows: the fields of a stop
	// have the stopping value; the fields that go with it may change (they are named below, beside their rule); the columns of the table's own
	// short list StopMayDiffer (time stamps and who saved) may change; and no other field differs, the key, the ids and what the server fetched
	// included. It is asked only when the record cannot be written; a function that fails here is a refusal. It reads now(): STABLE.
	`CREATE OR REPLACE FUNCTION setting_change_only_stops(p_table text, p_old jsonb, p_new jsonb) RETURNS boolean
LANGUAGE plpgsql STABLE AS $$
DECLARE
	v_may text[];
	v_old jsonb;
	v_new jsonb;
	v_o jsonb;
	v_n jsonb;
	v_stopped boolean := false;
	v_paused boolean := false;
	v_here boolean;
	v_key text;
	i integer;
BEGIN
	IF p_old IS NULL OR p_new IS NULL OR jsonb_typeof(p_old) IS DISTINCT FROM 'object' OR jsonb_typeof(p_new) IS DISTINCT FROM 'object' THEN
		RETURN false;
	END IF;
	v_may := CASE p_table
		WHEN 'workspaces' THEN {{STOP_MAY_DIFFER:workspaces}}
		WHEN 'sender_domains' THEN {{STOP_MAY_DIFFER:sender_domains}}
		WHEN 'automations' THEN {{STOP_MAY_DIFFER:automations}}
		WHEN 'broadcasts' THEN {{STOP_MAY_DIFFER:broadcasts}}
	END;
	IF v_may IS NULL THEN
		RETURN false;
	END IF;
	v_old := p_old - v_may;
	v_new := p_new - v_may;

	IF p_table = 'workspaces' THEN
		-- the pause of all marketing, switched on: only its own five fields go with it (its switch, its time, who, their name and why); any other
		-- key in it, and any other rule, must be equal on both sides
		IF coalesce((v_new #>> '{settings,sending_rules,marketing_pause,on}')::boolean, false)
			AND NOT coalesce((v_old #>> '{settings,sending_rules,marketing_pause,on}')::boolean, false) THEN
			FOREACH v_key IN ARRAY ARRAY['on', 'since', 'by', 'by_name', 'reason'] LOOP
				v_old := v_old #- ARRAY['settings', 'sending_rules', 'marketing_pause', v_key];
				v_new := v_new #- ARRAY['settings', 'sending_rules', 'marketing_pause', v_key];
			END LOOP;
			v_stopped := true;
			v_paused := true;
		END IF;
		-- an integration: its sending switched off, its limit per minute lowered or added, a destination slowed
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
				v_here := false;
				IF coalesce((v_o ->> 'enabled')::boolean, true) AND (v_n ->> 'enabled') = 'false' THEN
					v_o := v_o - ARRAY['enabled', 'disabled_reason', 'disabled_at', 'disabled_by'];
					v_n := v_n - ARRAY['enabled', 'disabled_reason', 'disabled_at', 'disabled_by'];
					v_here := true;
				END IF;
				IF setting_change_limit_lowered(v_o #> '{email_provider,rate_limit_per_minute}', v_n #> '{email_provider,rate_limit_per_minute}') THEN
					v_o := v_o #- '{email_provider,rate_limit_per_minute}';
					v_n := v_n #- '{email_provider,rate_limit_per_minute}';
					v_here := true;
				END IF;
				IF (v_o #> '{email_provider,destination_slowdowns}') IS DISTINCT FROM (v_n #> '{email_provider,destination_slowdowns}')
					AND setting_change_slowdowns_stop(v_o #> '{email_provider,destination_slowdowns}', v_n #> '{email_provider,destination_slowdowns}') THEN
					v_o := v_o #- '{email_provider,destination_slowdowns}';
					v_n := v_n #- '{email_provider,destination_slowdowns}';
					v_here := true;
				END IF;
				IF v_here THEN
					-- the integration's own time stamp goes with the stop
					v_o := v_o - 'updated_at';
					v_n := v_n - 'updated_at';
					v_stopped := true;
				END IF;
				v_old := jsonb_set(v_old, ARRAY['integrations', i::text], v_o);
				v_new := jsonb_set(v_new, ARRAY['integrations', i::text], v_n);
			END LOOP;
		END IF;
		-- what is left of the pause is nothing, or the other keys that must be equal; a workspace that never saved its rules has none, or null, or
		-- an empty object, and the pause makes one with the pause alone: those are the same. This is done last and only for a pause, when every
		-- difference of an integration has been checked and cleared, and only while the rows still differ: it can then only make two rows equal
		-- that differ in nothing but how an empty set of rules is written.
		IF v_paused AND v_old IS DISTINCT FROM v_new THEN
			IF v_old #> '{settings,sending_rules,marketing_pause}' IS NULL OR v_old #> '{settings,sending_rules,marketing_pause}' IN ('null'::jsonb, '{}'::jsonb) THEN
				v_old := v_old #- '{settings,sending_rules,marketing_pause}';
			END IF;
			IF v_new #> '{settings,sending_rules,marketing_pause}' IS NULL OR v_new #> '{settings,sending_rules,marketing_pause}' IN ('null'::jsonb, '{}'::jsonb) THEN
				v_new := v_new #- '{settings,sending_rules,marketing_pause}';
			END IF;
			IF v_old #> '{settings,sending_rules}' IS NULL OR v_old #> '{settings,sending_rules}' IN ('null'::jsonb, '{}'::jsonb) THEN
				v_old := v_old #- '{settings,sending_rules}';
			END IF;
			IF v_new #> '{settings,sending_rules}' IS NULL OR v_new #> '{settings,sending_rules}' IN ('null'::jsonb, '{}'::jsonb) THEN
				v_new := v_new #- '{settings,sending_rules}';
			END IF;
		END IF;
	ELSIF p_table = 'broadcasts' THEN
		-- paused, from the statuses the pause route takes (processing and processed) and from scheduled, or cancelled (a cancelled one stays
		-- cancelled), with the reason: a draft, a finished or a failed broadcast is not paused, and a resume is no stop
		IF ((v_new ->> 'status') = 'paused' AND (v_old ->> 'status') IN ('scheduled', 'processing', 'processed'))
			OR ((v_new ->> 'status') = 'cancelled' AND (v_old ->> 'status') IS DISTINCT FROM 'cancelled') THEN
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
		-- held, with its reason and who: from active, and from one hold to another (a gate's hold made a person's, a listing's hold made a gate's);
		-- a release, a hold to active, is no stop. A hold that a listing makes writes the verdict with it (its status, since, when it was checked
		-- and what the vendor answered), and those go with the stop.
		IF (v_old ->> 'state') IN ('active', 'held_gate', 'held_blocklist', 'held_manual') AND (v_new ->> 'state') IN ('held_gate', 'held_blocklist', 'held_manual')
			AND (v_old ->> 'state') IS DISTINCT FROM (v_new ->> 'state') THEN
			v_old := v_old - ARRAY['state', 'state_reason', 'state_by'];
			v_new := v_new - ARRAY['state', 'state_reason', 'state_by'];
			IF (p_new ->> 'state') = 'held_blocklist' THEN
				v_old := v_old - ARRAY['blocklist_status', 'blocklist_since', 'blocklist_checked_at', 'vendor_info'];
				v_new := v_new - ARRAY['blocklist_status', 'blocklist_since', 'blocklist_checked_at', 'vendor_info'];
			END IF;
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
	// The row a table makes of itself when nothing is said: each column's own default (evaluated from the catalogue, so a column added later is
	// in it without anybody doing anything), and null where a column has none.
	`CREATE OR REPLACE FUNCTION setting_change_default_row(p_table text) RETURNS jsonb
LANGUAGE plpgsql STABLE AS $$
DECLARE
	v_row jsonb := '{}'::jsonb;
	v_column record;
	v_value jsonb;
BEGIN
	FOR v_column IN
		SELECT a.attname::text AS name, pg_get_expr(d.adbin, d.adrelid) AS expr
		FROM pg_attribute a
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE a.attrelid = to_regclass(p_table) AND a.attnum > 0 AND NOT a.attisdropped
	LOOP
		IF v_column.expr IS NULL THEN
			v_value := 'null'::jsonb;
		ELSE
			EXECUTE 'SELECT to_jsonb(' || v_column.expr || ')' INTO v_value;
		END IF;
		v_row := v_row || jsonb_build_object(v_column.name, v_value);
	END LOOP;
	RETURN v_row;
END
$$`,
	// A row that is made, asked about when the record cannot be written (only a sender domain has one that matters: a domain with no row yet is made
	// by an insert, and the hold, the growth hold or the lowering of its limit that the request is for follow it). It goes through when it is the
	// row the product makes for a domain it sees first, the seed limit and the defaults of every column, or differs from it by stops only.
	`CREATE OR REPLACE FUNCTION setting_change_fresh_row_only_stops(p_table text, p_new jsonb) RETURNS boolean
LANGUAGE plpgsql STABLE AS $$
DECLARE
	v_may text[] := {{STOP_MAY_DIFFER:sender_domains}};
	v_default jsonb;
BEGIN
	IF p_table IS DISTINCT FROM 'sender_domains' OR p_new IS NULL OR jsonb_typeof(p_new) IS DISTINCT FROM 'object' THEN
		RETURN false;
	END IF;
	v_default := setting_change_default_row(p_table) || jsonb_build_object('domain', p_new -> 'domain', 'daily_cap', {{SEED_DAILY_CAP}});
	RETURN (v_default - v_may) = (p_new - v_may) OR setting_change_only_stops(p_table, v_default, p_new);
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
	v_entry jsonb;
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
		-- The columns that say who and how are text the server was handed (a reason, a route): an address in them is "[address]" and a link is cut
		-- to its scheme and host, as every text of the record is. The email of a person or a key is what the record is for, and stays.
		v_route := left(setting_changes_clean_text(v_route), 200);
		v_reason := left(setting_changes_clean_text(v_reason), 500);
		IF v_kind NOT IN ('user', 'key') THEN
			v_who := left(setting_changes_clean_text(v_who), 100);
			v_name := left(setting_changes_clean_text(v_name), 200);
			v_request := left(setting_changes_clean_text(v_request), 64);
		END IF;

		FOR i IN 2 .. TG_NARGS - 1 LOOP
			v_arg := TG_ARGV[i];
			IF left(v_arg, 1) = '-' THEN
				v_skip := v_skip || substr(v_arg, 2);
			ELSIF left(v_arg, 1) = '!' THEN
				v_skip := v_skip || v_arg;
			ELSE
				v_columns := v_columns || v_arg;
			END IF;
		END LOOP;

		FOREACH v_column IN ARRAY v_columns LOOP
			EXIT WHEN v_total > {{MAX_FIELDS}};
			FOR r IN SELECT * FROM setting_changes_walk(v_column, v_column, v_old -> v_column, v_new -> v_column, 0, {{MAX_FIELDS}} + 1 - v_total, v_skip) LOOP
				v_total := v_total + 1;
				IF v_total <= {{MAX_FIELDS}} THEN
					-- No value is stored over {{MAX_BYTES}} bytes: the reorder of a long list and the summary of an entry made whole included.
					v_entry := r.entry;
					IF octet_length(v_entry::text) > {{MAX_BYTES}} THEN
						v_entry := jsonb_build_object('changed', true, 'length', octet_length(v_entry::text));
					END IF;
					v_changes := v_changes || jsonb_build_object(r.path, v_entry);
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
		ELSIF NOT v_goes_on AND TG_OP = 'INSERT' THEN
			BEGIN
				v_goes_on := setting_change_fresh_row_only_stops(TG_TABLE_NAME, v_new);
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
		-- The refusal rolls the transaction back, and the count of failures with it, so the server counts a refusal itself, in a statement of its own
		-- after the rollback, from what the error says: the table, the workspace, and who and which row (ids only: no name and no address).
		RAISE EXCEPTION 'The change was not saved: it could not be recorded in setting_changes (table %, SQLSTATE %). Nothing was changed.', TG_TABLE_NAME, v_state
			USING ERRCODE = 'BRG01', HINT = 'The record of changes is broken; ask whoever runs the server.', TABLE = TG_TABLE_NAME,
				DETAIL = jsonb_build_object('sqlstate', v_state, 'table', TG_TABLE_NAME,
					'workspace', coalesce(nullif(CASE WHEN TG_ARGV[1] <> '' THEN coalesce(v_row ->> TG_ARGV[1], '') END, ''), nullif(current_setting('brg.workspace_id', true), ''), ''),
					'who_kind', coalesce(v_kind, ''), 'who', left(coalesce(v_who, ''), 100), 'which', left(coalesce(v_which, ''), 200))::text;
	END;
	RETURN NULL;
END
$$`,
}
