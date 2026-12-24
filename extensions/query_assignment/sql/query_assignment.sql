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


-- Needs shared_preload_libraries = 'query_assignment' and resource groups.
-- start_ignore
DROP EXTENSION IF EXISTS query_assignment;
DROP ROLE IF EXISTS qa_user;
DROP ROLE IF EXISTS qa_admin;
DROP RESOURCE GROUP qa_own;
DROP RESOURCE GROUP qa_etl;
DROP RESOURCE GROUP qa_bi;
-- end_ignore
CREATE EXTENSION query_assignment;
CREATE RESOURCE GROUP qa_own WITH (cpu_max_percent=10, concurrency=5);
CREATE RESOURCE GROUP qa_etl WITH (cpu_max_percent=10, concurrency=5);
CREATE RESOURCE GROUP qa_bi WITH (cpu_max_percent=10, concurrency=5);
CREATE ROLE qa_user RESOURCE GROUP qa_own;
CREATE ROLE qa_admin SUPERUSER;
CREATE FUNCTION my_group() RETURNS text LANGUAGE sql SECURITY DEFINER AS
  'SELECT rsgname FROM pg_stat_activity WHERE pid = pg_backend_pid()';
CREATE FUNCTION my_rule() RETURNS text LANGUAGE sql SECURITY DEFINER AS
  'SELECT rule FROM query_assignment.sessions() WHERE pid = pg_backend_pid()';

-- No rules yet.
SET ROLE qa_user;
SELECT my_group(), my_rule();
RESET ROLE;

-- The first rule that matches wins. All tags of a rule must be there.
SELECT query_assignment.set_rules($$[
  {"name": "off", "group": "qa_bi", "tags": "app=etl", "enabled": false},
  {"name": "nightly", "group": "qa_bi", "tags": "app=etl; run=nightly"},
  {"name": "etl", "group": "qa_etl", "tags": "app=etl"},
  {"name": "report", "group": "qa_bi", "role": "qa_user", "database": "contrib_regression", "application": "report"},
  {"name": "gone", "group": "qa_missing", "tags": "app=gone"},
  {"name": "system", "group": "system_group", "tags": "app=system"},
  {"name": "admin", "group": "qa_bi", "role": "qa_admin", "tags": "app=admin"}
]$$) IS NOT NULL AS saved;
SELECT r->>'enabled' AS enabled, r->>'name' AS name, r->>'group' AS "group", r->>'role' AS role,
       r->>'database' AS database, r->>'application' AS application, r->>'tags' AS tags
  FROM query_assignment.rules(), json_array_elements(rules) r;

SET ROLE qa_user;
SELECT my_group(), my_rule();
SET query_assignment.tags = 'app=etl';
SELECT my_group(), my_rule();
SET query_assignment.tags = 'run=nightly;; x=y ;app=etl;';
SELECT my_group(), my_rule();
-- A longer value is another tag.
SET query_assignment.tags = 'app=etl2;xapp=etl';
SELECT my_group(), my_rule();
SET application_name = 'report';
SELECT my_group(), my_rule();
RESET application_name;

-- A group that does not exist or cannot run queries: the group of the role.
SET query_assignment.tags = 'app=gone';
SELECT my_group(), my_rule();
SET query_assignment.tags = 'app=system';
SELECT my_group(), my_rule();

-- A transaction keeps its group.
SET query_assignment.tags = 'app=etl';
BEGIN;
SELECT my_group();
SET query_assignment.tags = '';
SELECT my_group();
COMMIT;
SELECT my_group();

-- A superuser needs a rule that names the role.
SET ROLE qa_admin;
SET query_assignment.tags = 'app=etl';
SELECT my_group(), my_rule();
SET query_assignment.tags = 'app=admin';
SELECT my_group(), my_rule();
RESET ROLE;
RESET query_assignment.tags;

-- The check gives the same answers.
SELECT * FROM query_assignment.check_session('qa_user', 'any', 'psql', 'app=etl');
SELECT * FROM query_assignment.check_session('qa_user', 'any', 'psql', '');
SELECT * FROM query_assignment.check_session('qa_user', 'contrib_regression', 'report', '');
SELECT * FROM query_assignment.check_session('qa_user', 'any', 'psql', 'app=gone');
SELECT * FROM query_assignment.check_session('qa_admin', 'any', 'psql', 'app=etl');
SELECT * FROM query_assignment.check_session('qa_nobody', 'any', 'psql', '');

-- The switch, a rolled back change, and a change by someone else.
SET query_assignment.tags = 'app=etl';
SELECT query_assignment.set_enabled(false) IS NOT NULL AS saved;
SET ROLE qa_user;
SELECT my_group(), my_rule();
RESET ROLE;
SELECT enabled, json_array_length(rules) FROM query_assignment.rules();
BEGIN;
SELECT query_assignment.set_enabled(true) IS NOT NULL AS saved;
ROLLBACK;
SET ROLE qa_user;
SELECT my_group(), my_rule();
RESET ROLE;
SELECT query_assignment.set_enabled(true) IS NOT NULL AS saved;
SET ROLE qa_user;
SELECT my_group(), my_rule();
RESET ROLE;
SELECT query_assignment.set_rules('[]', true, 'old version');

-- Long tags are not cut in the middle of a character.
SELECT length(set_config('query_assignment.tags', 'a=' || repeat(U&'\00e9', 200), false));
SELECT octet_length(tags), length(tags) FROM query_assignment.sessions() WHERE pid = pg_backend_pid();
SELECT convert_to(tags, 'UTF8') IS NOT NULL AS valid FROM query_assignment.sessions() WHERE pid = pg_backend_pid();
RESET query_assignment.tags;

-- Rules that cannot be stored.
SELECT query_assignment.set_rules('[{"name": "x"}]');
SELECT query_assignment.set_rules('[{"name": "x\ty", "group": "qa_etl"}]');
SELECT query_assignment.set_rules('[{"name": "x", "group": "qa_etl"}, {"name": "x", "group": "qa_bi"}]');
ALTER ROLE ALL SET query_assignment.rules = 'nonsense';

-- Only superusers read and change the rules.
SET ROLE qa_user;
SELECT query_assignment.rules();
SET query_assignment.rules = '';
RESET ROLE;

SELECT query_assignment.set_rules('[]') IS NOT NULL AS saved;
ALTER ROLE ALL RESET query_assignment.rules;
DROP FUNCTION my_group();
DROP FUNCTION my_rule();
DROP EXTENSION query_assignment;
DROP ROLE qa_user;
DROP ROLE qa_admin;
DROP RESOURCE GROUP qa_own;
DROP RESOURCE GROUP qa_etl;
DROP RESOURCE GROUP qa_bi;
