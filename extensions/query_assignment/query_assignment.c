/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed
 * with this work for additional information regarding copyright
 * ownership. The ASF licenses this file to You under the Apache
 * License, Version 2.0 (the "License"); you may not use this file
 * except in compliance with the License. You may obtain a copy of the
 * License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
 * implied. See the License for the specific language governing
 * permissions and limitations under the License.
 */

/*
 * query_assignment: choose the resource group of a transaction from rules,
 * before it starts.
 *
 * The rules are the value of query_assignment.rules in pg_db_role_setting, set
 * for all roles and databases. That catalog is shared by all databases and
 * replicated to the standby coordinator. Each backend keeps a parsed copy and
 * reads it again after a relcache invalidation of the catalog.
 *
 * The hook runs in StartTransaction() of the coordinator. An error there fails
 * the user's query, so nothing here raises one because of a rule: a rule that
 * cannot be used leaves the transaction in the normal group of its role.
 */
#include "postgres.h"

#include "access/genam.h"
#include "access/htup_details.h"
#include "access/table.h"
#include "catalog/indexing.h"
#include "catalog/pg_db_role_setting.h"
#include "catalog/pg_resgroup.h"
#include "cdb/cdbvars.h"
#include "commands/dbcommands.h"
#include "commands/resgroupcmds.h"
#include "fmgr.h"
#include "funcapi.h"
#include "mb/pg_wchar.h"
#include "miscadmin.h"
#include "storage/ipc.h"
#include "storage/lmgr.h"
#include "storage/proc.h"
#include "storage/shmem.h"
#include "storage/spin.h"
#include "utils/array.h"
#include "utils/builtins.h"
#include "utils/fmgroids.h"
#include "utils/guc.h"
#include "utils/inval.h"
#include "utils/memutils.h"
#include "utils/rel.h"
#include "utils/resgroup.h"
#include "utils/snapmgr.h"
#include "utils/tuplestore.h"

PG_MODULE_MAGIC;

#define RULES_GUC	"query_assignment.rules"
#define TAGS_SIZE	256

/*
 * The stored text has one line per rule, with tab-separated fields:
 *     on or off, name, resource group, role, database, application name, tags
 * An empty condition matches everything. "off" as the first line switches all
 * rules off. The SQL functions convert it from and to JSON.
 */
typedef enum RuleField
{
	RULE_STATE,
	RULE_NAME,
	RULE_GROUP,
	RULE_ROLE,
	RULE_DATABASE,
	RULE_APPLICATION,
	RULE_TAGS,
	RULE_NFIELDS
} RuleField;

typedef struct Rule
{
	char	   *field[RULE_NFIELDS];
} Rule;

typedef struct RuleSet
{
	bool		enabled;
	int			nrules;
	Rule	   *rules;
} RuleSet;

/* What a session's last transaction was decided on, for sessions(). */
typedef struct SessionSlot
{
	slock_t		mutex;
	int			pid;
	int			sess_id;
	char		rule[NAMEDATALEN];
	char		tags[TAGS_SIZE];
} SessionSlot;

void		_PG_init(void);

PG_FUNCTION_INFO_V1(query_assignment_invalidate);
PG_FUNCTION_INFO_V1(query_assignment_evaluate);
PG_FUNCTION_INFO_V1(query_assignment_sessions);

static char *rules_guc = NULL;
static char *tags_guc = NULL;

static MemoryContext rules_context = NULL;
static RuleSet *current_rules = NULL;

/* The rules are current while both are equal. */
static uint64 rules_generation = 1;
static uint64 loaded_generation = 0;

static SessionSlot *slots = NULL;

static resgroup_assign_hook_type prev_assign_hook = NULL;
static shmem_startup_hook_type prev_shmem_startup_hook = NULL;
#if PG_VERSION_NUM >= 150000
static shmem_request_hook_type prev_shmem_request_hook = NULL;
#endif

/*
 * Parse the stored text into the current memory context. Returns NULL and sets
 * *problem when it is malformed.
 */
static RuleSet *
parse_rules(const char *text, const char **problem)
{
	RuleSet    *set = palloc0(sizeof(RuleSet));
	char	   *rest = pstrdup(text);
	char	   *line;
	int			nlines = 1;

	for (const char *p = text; *p; p++)
		if (*p == '\n')
			nlines++;
	set->enabled = true;
	set->rules = palloc0(nlines * sizeof(Rule));

	for (int lineno = 0; (line = strsep(&rest, "\n")) != NULL; lineno++)
	{
		Rule		rule;
		int			nfields = 0;
		char	   *field;

		if (lineno == 0 && strcmp(line, "off") == 0)
		{
			set->enabled = false;
			continue;
		}
		if (*line == '\0')
			continue;

		while ((field = strsep(&line, "\t")) != NULL)
		{
			if (nfields < RULE_NFIELDS)
				rule.field[nfields] = field;
			nfields++;
		}
		if (nfields != RULE_NFIELDS)
		{
			*problem = "a rule must have 7 fields";
			return NULL;
		}
		if (*rule.field[RULE_NAME] == '\0' || *rule.field[RULE_GROUP] == '\0')
		{
			*problem = "a rule must have a name and a resource group";
			return NULL;
		}
		if (strcmp(rule.field[RULE_STATE], "on") == 0)
			set->rules[set->nrules++] = rule;
	}
	return set;
}

static bool
check_rules(char **newval, void **extra, GucSource source)
{
	MemoryContext context;
	MemoryContext old;
	const char *problem = NULL;

	if (*newval == NULL || **newval == '\0')
		return true;

	context = AllocSetContextCreate(CurrentMemoryContext, "query_assignment check",
									ALLOCSET_SMALL_SIZES);
	old = MemoryContextSwitchTo(context);
	parse_rules(*newval, &problem);
	MemoryContextSwitchTo(old);
	MemoryContextDelete(context);

	if (problem != NULL)
		GUC_check_errdetail("%s", problem);
	return problem == NULL;
}

/* Skip spaces and separators, and return the length of the next tag. */
static size_t
next_tag(const char **p)
{
	size_t		len;

	*p += strspn(*p, "; ");
	len = strcspn(*p, ";");
	while (len > 0 && (*p)[len - 1] == ' ')
		len--;
	return len;
}

/* Does the session have each tag of the rule? */
static bool
tags_match(const char *wanted, const char *tags)
{
	size_t		wlen;

	while ((wlen = next_tag(&wanted)) > 0)
	{
		const char *t = tags;
		size_t		tlen;

		while ((tlen = next_tag(&t)) > 0)
		{
			if (tlen == wlen && memcmp(t, wanted, wlen) == 0)
				break;
			t += tlen;
		}
		if (tlen == 0)
			return false;
		wanted += wlen;
	}
	return true;
}

/*
 * The first rule that matches, or NULL. A superuser is only matched by a rule
 * that names the role, so that a general rule cannot put administrators into a
 * full group.
 */
static const Rule *
find_rule(const RuleSet *set, const char *role, bool is_superuser,
		  const char *database, const char *application, const char *tags)
{
	if (set == NULL || !set->enabled)
		return NULL;

	for (int i = 0; i < set->nrules; i++)
	{
		const Rule *rule = &set->rules[i];
		char	   *const *f = rule->field;

		if (*f[RULE_ROLE] ? strcmp(f[RULE_ROLE], role) != 0 : is_superuser)
			continue;
		if (*f[RULE_DATABASE] && strcmp(f[RULE_DATABASE], database) != 0)
			continue;
		if (*f[RULE_APPLICATION] && strcmp(f[RULE_APPLICATION], application) != 0)
			continue;
		if (!tags_match(f[RULE_TAGS], tags))
			continue;
		return rule;
	}
	return NULL;
}

/*
 * The resource group of a rule, or InvalidOid when it does not exist. Nothing
 * can run in system_group, a transaction would wait there forever.
 */
static Oid
rule_group(const Rule *rule)
{
	Oid			group = get_resgroup_oid(rule->field[RULE_GROUP], true);

	return group == SYSTEMRESGROUP_OID ? InvalidOid : group;
}

/*
 * Read the stored rules. While maintenance locks the catalog, the old rules stay
 * in use and the next transaction tries again: waiting here would hold up the
 * query, and fail it with lock_timeout.
 */
static void
load_rules(void)
{
	Relation	rel;
	ScanKeyData keys[2];
	SysScanDesc scan;
	HeapTuple	tuple;
	MemoryContext old;
	uint64		generation = rules_generation;

	if (!ConditionalLockRelationOid(DbRoleSettingRelationId, AccessShareLock))
		return;
	rel = table_open(DbRoleSettingRelationId, NoLock);

	if (rules_context == NULL)
		rules_context = AllocSetContextCreate(TopMemoryContext, "query_assignment rules",
											  ALLOCSET_SMALL_SIZES);
	current_rules = NULL;
	MemoryContextReset(rules_context);

	ScanKeyInit(&keys[0], Anum_pg_db_role_setting_setdatabase,
				BTEqualStrategyNumber, F_OIDEQ, ObjectIdGetDatum(InvalidOid));
	ScanKeyInit(&keys[1], Anum_pg_db_role_setting_setrole,
				BTEqualStrategyNumber, F_OIDEQ, ObjectIdGetDatum(InvalidOid));
	/* Without the index, because REINDEX locks it. The catalog is small. */
	scan = systable_beginscan(rel, InvalidOid, false, NULL, 2, keys);
	tuple = systable_getnext(scan);
	if (HeapTupleIsValid(tuple))
	{
		bool		isnull;
		Datum		value = heap_getattr(tuple, Anum_pg_db_role_setting_setconfig,
										 RelationGetDescr(rel), &isnull);

		if (!isnull)
		{
			ArrayType  *settings = DatumGetArrayTypeP(value);
			Datum	   *elems;
			int			nelems;

			deconstruct_array(settings, TEXTOID, -1, false, TYPALIGN_INT,
							  &elems, NULL, &nelems);
			for (int i = 0; i < nelems; i++)
			{
				char	   *setting = TextDatumGetCString(elems[i]);
				const char *problem;

				if (strncmp(setting, RULES_GUC "=", strlen(RULES_GUC "=")) != 0)
					continue;
				old = MemoryContextSwitchTo(rules_context);
				current_rules = parse_rules(setting + strlen(RULES_GUC "="), &problem);
				MemoryContextSwitchTo(old);
				if (current_rules == NULL)
					ereport(LOG, (errmsg("query_assignment: rules are ignored: %s", problem)));
			}
		}
	}
	systable_endscan(scan);
	table_close(rel, AccessShareLock);

	/* Not reached after an error, and not current if invalidated meanwhile. */
	loaded_generation = generation;
}

static void
rules_changed(Datum arg, Oid relid)
{
	if (relid == InvalidOid || relid == DbRoleSettingRelationId)
		rules_generation++;
}

static void
report_session(const Rule *rule)
{
	int			i = MyProc->pgprocno;
	int			tags_len;

	if (slots == NULL || i >= MaxConnections)
		return;

	/* Do not cut long tags in the middle of a character. */
	tags_len = pg_mbcliplen(tags_guc, strlen(tags_guc), TAGS_SIZE - 1);

	SpinLockAcquire(&slots[i].mutex);
	slots[i].pid = MyProcPid;
	slots[i].sess_id = gp_session_id;
	strlcpy(slots[i].rule, rule ? rule->field[RULE_NAME] : "", NAMEDATALEN);
	memcpy(slots[i].tags, tags_guc, tags_len);
	slots[i].tags[tags_len] = '\0';
	SpinLockRelease(&slots[i].mutex);
}

static Oid
assign_group(void)
{
	static char *database = NULL;
	static LocalTransactionId last_lxid = InvalidLocalTransactionId;
	const Rule *rule = NULL;
	Oid			group = InvalidOid;

	if (MyBackendType != B_BACKEND)
		return prev_assign_hook ? prev_assign_hook() : InvalidOid;

	if (loaded_generation != rules_generation)
		load_rules();

	if (current_rules != NULL && current_rules->enabled && current_rules->nrules > 0)
	{
		char	   *role = GetUserNameFromId(GetUserId(), true);

		/* A database cannot be renamed while a session uses it. */
		if (database == NULL)
		{
			char	   *name = get_database_name(MyDatabaseId);

			if (name != NULL)
				database = MemoryContextStrdup(TopMemoryContext, name);
		}
		if (role != NULL && database != NULL)
			rule = find_rule(current_rules, role, superuser(), database,
							 application_name ? application_name : "", tags_guc);

		/*
		 * A second call before the transaction has a snapshot means that the
		 * group was dropped while the query waited for it. The catalog cache
		 * may not know that yet.
		 */
		if (rule != NULL && (MyProc->lxid != last_lxid || ActiveSnapshotSet()))
			group = rule_group(rule);
	}
	last_lxid = MyProc->lxid;
	report_session(rule);

	if (group == InvalidOid && prev_assign_hook)
		group = prev_assign_hook();
	return group;
}

/* Make all sessions read the rules again when this transaction commits. */
Datum
query_assignment_invalidate(PG_FUNCTION_ARGS)
{
	CacheInvalidateRelcacheByRelid(DbRoleSettingRelationId);
	PG_RETURN_VOID();
}

/*
 * evaluate(rules, role, is_superuser, database, application, tags): the name
 * and the resource group of the first rule that matches, with the code that
 * the hook uses. The group is NULL when it cannot be used.
 */
Datum
query_assignment_evaluate(PG_FUNCTION_ARGS)
{
	TupleDesc	tupdesc;
	const char *problem;
	RuleSet    *set;
	const Rule *rule;
	Datum		values[2];
	bool		nulls[2] = {false, false};

	if (get_call_result_type(fcinfo, NULL, &tupdesc) != TYPEFUNC_COMPOSITE)
		elog(ERROR, "return type must be a row type");

	set = parse_rules(text_to_cstring(PG_GETARG_TEXT_PP(0)), &problem);
	if (set == NULL)
		ereport(ERROR,
				(errcode(ERRCODE_INVALID_PARAMETER_VALUE), errmsg("%s", problem)));

	rule = find_rule(set,
					 text_to_cstring(PG_GETARG_TEXT_PP(1)),
					 PG_GETARG_BOOL(2),
					 text_to_cstring(PG_GETARG_TEXT_PP(3)),
					 text_to_cstring(PG_GETARG_TEXT_PP(4)),
					 text_to_cstring(PG_GETARG_TEXT_PP(5)));
	if (rule == NULL)
		PG_RETURN_NULL();

	values[0] = CStringGetTextDatum(rule->field[RULE_NAME]);
	values[1] = CStringGetTextDatum(rule->field[RULE_GROUP]);
	nulls[1] = rule_group(rule) == InvalidOid;
	PG_RETURN_DATUM(HeapTupleGetDatum(heap_form_tuple(BlessTupleDesc(tupdesc), values, nulls)));
}

/* sessions(): tags and matched rule of each session's last transaction. */
Datum
query_assignment_sessions(PG_FUNCTION_ARGS)
{
	ReturnSetInfo *rsinfo = (ReturnSetInfo *) fcinfo->resultinfo;
	TupleDesc	tupdesc;
	Tuplestorestate *tupstore;
	MemoryContext old;

	if (slots == NULL)
		ereport(ERROR,
				(errcode(ERRCODE_OBJECT_NOT_IN_PREREQUISITE_STATE),
				 errmsg("query_assignment must be loaded with shared_preload_libraries")));
	if (rsinfo == NULL || !IsA(rsinfo, ReturnSetInfo) ||
		!(rsinfo->allowedModes & SFRM_Materialize) ||
		get_call_result_type(fcinfo, NULL, &tupdesc) != TYPEFUNC_COMPOSITE)
		elog(ERROR, "sessions() was called in a context that does not accept a set");

	old = MemoryContextSwitchTo(rsinfo->econtext->ecxt_per_query_memory);
	tupdesc = CreateTupleDescCopy(tupdesc);
	tupstore = tuplestore_begin_heap(true, false, work_mem);
	MemoryContextSwitchTo(old);

	for (int i = 0; i < MaxConnections; i++)
	{
		SessionSlot slot;
		Datum		values[4];
		bool		nulls[4] = {false, false, false, false};

		SpinLockAcquire(&slots[i].mutex);
		slot = slots[i];
		SpinLockRelease(&slots[i].mutex);

		/* The slot of a session that has ended keeps its old pid. */
		if (slot.pid == 0 || GetPGProcByNumber(i)->pid != slot.pid)
			continue;

		values[0] = Int32GetDatum(slot.pid);
		values[1] = Int32GetDatum(slot.sess_id);
		values[2] = CStringGetTextDatum(slot.tags);
		values[3] = CStringGetTextDatum(slot.rule);
		/* The session can be in a database with another encoding. */
		nulls[2] = slot.tags[0] == '\0' || !pg_verifymbstr(slot.tags, strlen(slot.tags), true);
		nulls[3] = slot.rule[0] == '\0' || !pg_verifymbstr(slot.rule, strlen(slot.rule), true);
		tuplestore_putvalues(tupstore, tupdesc, values, nulls);
	}

	rsinfo->returnMode = SFRM_Materialize;
	rsinfo->setResult = tupstore;
	rsinfo->setDesc = tupdesc;
	return (Datum) 0;
}

static Size
slots_size(void)
{
	return mul_size(MaxConnections, sizeof(SessionSlot));
}

#if PG_VERSION_NUM >= 150000
static void
shmem_request(void)
{
	if (prev_shmem_request_hook)
		prev_shmem_request_hook();
	RequestAddinShmemSpace(slots_size());
}
#endif

static void
shmem_startup(void)
{
	bool		found;

	if (prev_shmem_startup_hook)
		prev_shmem_startup_hook();

	slots = ShmemInitStruct("query_assignment sessions", slots_size(), &found);
	if (!found)
	{
		memset(slots, 0, slots_size());
		for (int i = 0; i < MaxConnections; i++)
			SpinLockInit(&slots[i].mutex);
	}
}

void
_PG_init(void)
{
	/* CREATE EXTENSION also loads the library where it is not preloaded. */
	if (!process_shared_preload_libraries_in_progress)
		return;

	DefineCustomStringVariable("query_assignment.tags",
							   "Tags of the session's queries, as name=value;name=value.",
							   NULL, &tags_guc, "", PGC_USERSET,
							   GUC_GPDB_NO_SYNC, NULL, NULL, NULL);
	DefineCustomStringVariable(RULES_GUC,
							   "Stored assignment rules. Use query_assignment.set_rules() to change them.",
							   NULL, &rules_guc, "", PGC_SUSET,
							   GUC_GPDB_NO_SYNC | GUC_SUPERUSER_ONLY | GUC_NOT_IN_SAMPLE,
							   check_rules, NULL, NULL);

#if PG_VERSION_NUM >= 150000
	prev_shmem_request_hook = shmem_request_hook;
	shmem_request_hook = shmem_request;
#else
	RequestAddinShmemSpace(slots_size());
#endif
	prev_shmem_startup_hook = shmem_startup_hook;
	shmem_startup_hook = shmem_startup;

	CacheRegisterRelcacheCallback(rules_changed, (Datum) 0);

	prev_assign_hook = resgroup_assign_hook;
	resgroup_assign_hook = assign_group;
}
