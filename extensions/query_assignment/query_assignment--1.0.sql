-- Licensed to the Apache Software Foundation (ASF) under one or more
-- contributor license agreements. See the NOTICE file distributed
-- with this work for additional information regarding copyright
-- ownership. The ASF licenses this file to You under the Apache
-- License, Version 2.0 (the "License"); you may not use this file
-- except in compliance with the License. You may obtain a copy of the
-- License at
--
--    http://www.apache.org/licenses/LICENSE-2.0
--
-- Unless required by applicable law or agreed to in writing, software
-- distributed under the License is distributed on an "AS IS" BASIS,
-- WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
-- implied. See the License for the specific language governing
-- permissions and limitations under the License.

\echo Use "CREATE EXTENSION query_assignment" to load this file. \quit

CREATE FUNCTION evaluate(rules text, role text, is_superuser boolean, database text,
                         application text, tags text,
                         OUT rule text, OUT resource_group text)
AS 'MODULE_PATHNAME', 'query_assignment_evaluate' LANGUAGE C STRICT;

CREATE FUNCTION invalidate() RETURNS void
AS 'MODULE_PATHNAME', 'query_assignment_invalidate' LANGUAGE C STRICT;

CREATE FUNCTION sessions(OUT pid integer, OUT sess_id integer, OUT tags text, OUT rule text)
RETURNS SETOF record
AS 'MODULE_PATHNAME', 'query_assignment_sessions' LANGUAGE C STRICT;
COMMENT ON FUNCTION sessions() IS 'tags and assignment rule of the last transaction of each session';

-- The stored text, see query_assignment.c for its format.
CREATE FUNCTION stored_rules() RETURNS text LANGUAGE sql STABLE AS $$
  SELECT coalesce((
    SELECT substr(setting, length('query_assignment.rules=') + 1)
    FROM pg_catalog.pg_db_role_setting s, unnest(s.setconfig) AS setting
    WHERE s.setdatabase = 0 AND s.setrole = 0
      AND starts_with(setting, 'query_assignment.rules=')), '')
$$;

CREATE FUNCTION rules_to_text(rules json, enabled boolean) RETURNS text
LANGUAGE plpgsql AS $$
DECLARE
  result text;
BEGIN
  IF EXISTS (SELECT FROM json_array_elements(rules) r, json_each_text(r) f
             WHERE f.value ~ '[[:cntrl:]]') THEN
    RAISE EXCEPTION 'a rule must not contain tabs, line breaks or other control characters';
  END IF;
  SELECT string_agg(concat_ws(chr(9),
           CASE WHEN (r->>'enabled')::boolean IS FALSE THEN 'off' ELSE 'on' END,
           coalesce(r->>'name', ''), coalesce(r->>'group', ''), coalesce(r->>'role', ''),
           coalesce(r->>'database', ''), coalesce(r->>'application', ''),
           coalesce(r->>'tags', '')), chr(10) ORDER BY n)
    INTO result
    FROM json_array_elements(rules) WITH ORDINALITY AS a(r, n);
  RETURN CASE WHEN enabled THEN '' ELSE 'off' || chr(10) END || coalesce(result, '');
END
$$;

CREATE FUNCTION rules(OUT rules json, OUT enabled boolean, OUT version text)
LANGUAGE sql STABLE AS $$
  SELECT coalesce((
           SELECT json_agg(json_build_object(
                    'enabled', f[1] = 'on', 'name', f[2], 'group', f[3], 'role', f[4],
                    'database', f[5], 'application', f[6], 'tags', f[7]) ORDER BY n)
           FROM (SELECT string_to_array(line, chr(9)) AS f, n
                 FROM unnest(string_to_array(stored, chr(10))) WITH ORDINALITY AS l(line, n)) AS lines
           WHERE array_length(f, 1) = 7), '[]'),
         split_part(stored, chr(10), 1) <> 'off',
         md5(stored)
  FROM query_assignment.stored_rules() AS stored
$$;
COMMENT ON FUNCTION rules() IS 'the assignment rules in their order';

CREATE FUNCTION set_rules(rules json, enabled boolean DEFAULT true, expected_version text DEFAULT NULL)
RETURNS text LANGUAGE plpgsql AS $$
DECLARE
  stored text;
BEGIN
  -- One change at a time, also from other databases: the row is shared.
  LOCK TABLE pg_catalog.pg_db_role_setting IN SHARE ROW EXCLUSIVE MODE;
  IF expected_version <> md5(query_assignment.stored_rules()) THEN
    RAISE EXCEPTION 'the assignment rules were changed by someone else'
      USING ERRCODE = 'serialization_failure';
  END IF;
  IF EXISTS (SELECT FROM json_array_elements(rules) AS r GROUP BY r->>'name' HAVING count(*) > 1) THEN
    RAISE EXCEPTION 'two rules have the same name' USING ERRCODE = 'invalid_parameter_value';
  END IF;
  stored := query_assignment.rules_to_text(rules, enabled);
  EXECUTE format('ALTER ROLE ALL SET query_assignment.rules = %L', stored);
  PERFORM query_assignment.invalidate();
  RETURN md5(stored);
END
$$;
COMMENT ON FUNCTION set_rules(json, boolean, text) IS
  'replace all assignment rules; running sessions use them from their next transaction';

CREATE FUNCTION set_enabled(enabled boolean) RETURNS text LANGUAGE sql AS $$
  SELECT query_assignment.set_rules(r.rules, set_enabled.enabled, r.version) FROM query_assignment.rules() AS r
$$;
COMMENT ON FUNCTION set_enabled(boolean) IS 'switch all assignment rules on or off';

CREATE FUNCTION check_session(role text, database text, application text, tags text,
                              OUT rule text, OUT rule_group text, OUT role_group text)
LANGUAGE plpgsql STABLE AS $$
DECLARE
  is_superuser boolean;
BEGIN
  SELECT r.rolsuper, g.rsgname INTO is_superuser, role_group
    FROM pg_catalog.pg_roles r LEFT JOIN pg_catalog.pg_resgroup g ON g.oid = r.rolresgroup
    WHERE r.rolname = role;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'role "%" does not exist', role USING ERRCODE = 'undefined_object';
  END IF;
  SELECT e.rule, e.resource_group INTO check_session.rule, rule_group
    FROM query_assignment.evaluate(query_assignment.stored_rules(), role, is_superuser, database, application, tags) AS e;
END
$$;
COMMENT ON FUNCTION check_session(text, text, text, text) IS
  'the rule and resource group that a session would get, and the normal group of its role';

REVOKE ALL ON ALL FUNCTIONS IN SCHEMA query_assignment FROM PUBLIC;
