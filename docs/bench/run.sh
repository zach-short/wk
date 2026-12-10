#!/bin/sh
# The row 19 benchmark. See docs/bench/METHOD.md for what each scenario measures and why.
#
#   sh docs/bench/run.sh --scenario A|A-cache|A-pool|B|C|C-parallel|D|D-capacity|E|F|G|G-queue|G-real [--fresh]
#
# BENCH_DATA where the CSVs go (default: docs/bench/data)
# RUNS       run every scenario this many times instead (a smoke test)
# BENCH_DIR  scratch directory for the clone and WK_HOME (made on first use; --fresh remakes it)
# SRC        the repository to clone (default: the ezhomesteading main checkout)
# BENCH_CFG_DIR  where ezhomesteading.toml and ezhomesteading.slots.toml are read from (default: ~/.wk).
#            For a Mac with no live ezhomesteading config, such as the MacBook: its archive folder.
# WK         the installed wk binary (default: /opt/homebrew/opt/wk/bin/wk)
#
# Row 36 (C-parallel, D-capacity) reads these; the defaults are the mini's run:
# C_MP       new.max_parallel values to compare (default: "2 4 6 10")
# C_BURSTS   burst sizes (default: "4 10")
# C_RUNS     rounds (default: 10)
# D_CAPS     heavy slot capacities to compare (default: "1 2 3 4 6")
# D_BUILDS   web builds started together (default: 6, at most 6)
# D_RUNS     rounds (default: 3)
# D_SWAP_MAX_MB   stop a run when swap used passes this (default: 4096)
# D_SWAP_GROW_MB  stop a run when swap used grows by more than this from the run's start (default: none)
# Row 43 preflight (D-capacity only): refuse to start, before the first run, when
# D_PRE_SWAP_MAX_MB   swap used is over this (default: 1024)
# D_PRE_FREE_MIN_PCT  the memory_pressure free percent is under this (default: 50)
# D_PRE_PROC_MAX_MB   one process holds more than this resident (default: 8192)
#
# Row 47 (G, G-queue, G-real), the gate cache. METHOD.md, "Scenario G", has the design:
# G_GATES    the gates of one step, "dir|command" separated by ";", each a cached check spelling
#            (default: "web|bunx tsc --noEmit;web|bun run lint")
# G_EDIT     the tracked file that the edit step changes and the revert step restores
#            (default: web/app/layout.tsx)
# G_RUNS     G rounds (default: 8)
# G_QUEUE_N  G-queue agent counts (default: "4 8")
# G_QUEUE_RUNS  G-queue rounds (default: 3)
# G_CHECK_CAP   the check capacity in the scratch machine.toml (default: the live value)
# G_REAL_LOG    the runs.log that G-real copies and reads (default: ~/.wk/slots/runs.log)
# G_REAL_FROM   the first day G-real counts (default: 2026-11-11)
# G_REAL_REPO   the repository folder name whose runs G-real counts (default: ezhomesteading)
#
# The gate commands below run inside this script on purpose: the owner allowed it on
# 2026-11-21 for the benchmark only, so the live PreToolUse hook does not wrap them in the
# live slots. Every wk call here uses the scratch WK_HOME and its scratch slots.
set -u

SCENARIO=""
FRESH=0
while [ $# -gt 0 ]; do
	case "$1" in
	--scenario) SCENARIO="$2"; shift 2 ;;
	--fresh) FRESH=1; shift ;;
	--build-job)
		# One scenario D build: <way> <web dir> <result file>. Writes "start end exit".
		js=$(perl -MTime::HiRes=time -e 'printf "%.3f", time')
		cd "$3" || exit 1
		if [ "$2" = slotted ]; then
			"${WK:-/opt/homebrew/opt/wk/bin/wk}" run --slot heavy --trim web/.next/cache -- bun run build >"$4.log" 2>&1
		else
			bun run build >"$4.log" 2>&1
		fi
		e=$?
		echo "$js $(perl -MTime::HiRes=time -e 'printf "%.3f", time') $e" > "$4"
		exit 0
		;;
	*) echo "usage: sh run.sh --scenario A|A-cache|A-pool|B|C|C-parallel|D|D-capacity|E|F|G|G-queue|G-real [--fresh]" >&2; exit 2 ;;
	esac
done
[ -n "$SCENARIO" ] || { echo "usage: sh run.sh --scenario A|A-cache|A-pool|B|C|C-parallel|D|D-capacity|E|F|G|G-queue|G-real [--fresh]" >&2; exit 2; }

HERE=$(cd "$(dirname "$0")" && pwd)
DATA=${BENCH_DATA:-$HERE/data}
BENCH_DIR=${BENCH_DIR:-/private/tmp/wk-bench}
SRC=${SRC:-/Users/zachshort/Developer/dan-short/ezhomesteading}
WK=${WK:-/opt/homebrew/opt/wk/bin/wk}
CFG_DIR=${BENCH_CFG_DIR:-$HOME/.wk}
B="$BENCH_DIR/ezh-bench"
H="$BENCH_DIR/wkhome"
# Row 34: one scratch WK_HOME per cache arm, each with its own template and template.json.
HC="$BENCH_DIR/wkhome-cache"
HS="$BENCH_DIR/wkhome-stale"
LOGS="$BENCH_DIR/logs"
export WK_HOME="$H"
export NEXT_TELEMETRY_DISABLED=1
unset WK_SLOT_HELD
UNTRACKED="web/.env backend/.env native/.env web/next-env.d.ts native/expo-env.d.ts .claude/settings.local.json"
BASELINE_COPIES="web/.env backend/.env native/.env web/next-env.d.ts native/expo-env.d.ts"

mkdir -p "$DATA"

# runs <n>: 1..n, or 1..$RUNS when RUNS is set (a smoke test).
runs() { seq 1 "${RUNS:-$1}"; }

now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
iso() { date +%Y-%m-%dT%H:%M:%S%z; }
dfree() { df -k / | awk 'NR==2 {print $4}'; }
load1() { sysctl -n vm.loadavg | awk '{print $2}'; }
load5() { sysctl -n vm.loadavg | awk '{print $3}'; }
memfree() { memory_pressure 2>/dev/null | awk '/free percentage/ {sub("%","",$NF); print $NF}'; }
sub() { echo "$1 - $2" | bc -l | awk '{printf "%.3f", $1}'; }

wkv() { "$WK" --version | awk '{print $2}'; }
wkc() { GOTOOLCHAIN=local go version -m "$WK" 2>/dev/null | awk -F= '/vcs.revision/ {print substr($2,1,12)}'; }

HEADER="scenario,way,run,step,seconds,df_free_kb_before,df_free_kb_after,exit,started_at,load1,load5,mem_free_pct,wk_version,wk_commit,ezh_commit,flag"

# row way run step seconds dfb dfa exit started flag
# A-pool adds one column, slot_age_s, from SLOT_AGE.
row() {
	f="$DATA/$SCENARIO.csv"
	if [ -n "${EXTRA_HEAD:-}" ]; then
		[ -f "$f" ] || echo "$HEADER,$EXTRA_HEAD" > "$f"
		echo "$SCENARIO,$1,$2,$3,$4,$5,$6,$7,$8,$RUN_L1,$RUN_L5,$RUN_MEM,$WKV,$WKC,$EZHC,$9,$EXTRA_VALS" >> "$f"
		return
	fi
	if [ "$SCENARIO" = A-pool ]; then
		[ -f "$f" ] || echo "$HEADER,slot_age_s" > "$f"
		echo "$SCENARIO,$1,$2,$3,$4,$5,$6,$7,$8,$RUN_L1,$RUN_L5,$RUN_MEM,$WKV,$WKC,$EZHC,$9,${SLOT_AGE:-}" >> "$f"
		return
	fi
	[ -f "$f" ] || echo "$HEADER" > "$f"
	echo "$SCENARIO,$1,$2,$3,$4,$5,$6,$7,$8,$RUN_L1,$RUN_L5,$RUN_MEM,$WKV,$WKC,$EZHC,$9" >> "$f"
}

setup() {
	if [ "$FRESH" = 1 ] && [ -d "$BENCH_DIR" ]; then
		for w in $(git -C "$B" worktree list --porcelain 2>/dev/null | awk '/^worktree / {print $2}' | grep -v "^$B\$"); do
			git -C "$B" worktree remove --force "$w" >/dev/null 2>&1
		done
		rm -rf "$B" "$H" "$HC" "$HS" "$LOGS"
	fi
	mkdir -p "$BENCH_DIR" "$LOGS"
	if [ ! -d "$B/.git" ]; then
		git clone --no-hardlinks -q "$SRC" "$B" || exit 1
		git -C "$B" remote remove origin
		mkdir -p "$B/.claude"
		for f in $UNTRACKED; do cp "$SRC/$f" "$B/$f" || exit 1; done
	fi
	if [ ! -f "$H/ezh-bench.base.toml" ]; then
		mkdir -p "$H/slots"
		sed '1s|.*|# Bench copy of ~/.wk/ezhomesteading.toml. Values unchanged.|' "$CFG_DIR/ezhomesteading.toml" > "$H/ezh-bench.base.toml"
		cp "$CFG_DIR/ezhomesteading.slots.toml" "$H/ezh-bench.slots.toml"
		sed "s|^dir = .*|dir = \"$H/slots\"|" "$HOME/.wk/machine.toml" > "$H/machine.toml"
		cp "$H/ezh-bench.base.toml" "$H/ezh-bench.toml"
	fi
	"$WK" --repo "$B" config show 2>/dev/null | head -1 | grep -q '(found)' || { echo "run.sh: wk config not found under $H" >&2; exit 1; }
	WKV=$(wkv); WKC=$(wkc); EZHC=$(git -C "$B" rev-parse --short=12 HEAD)
	if [ -f "$H/version" ]; then
		[ "$(cat "$H/version")" = "$WKV $WKC" ] || { echo "run.sh: wk changed from $(cat "$H/version") to $WKV $WKC; refusing" >&2; exit 1; }
	else
		echo "$WKV $WKC" > "$H/version"
	fi
	RUN_L1=; RUN_L5=; RUN_MEM=
}

# cfg <pool.sparse_size> <new.max_parallel> <gc.quiet_minutes>
cfg() {
	sed -e "s/^sparse_size = .*/sparse_size = $1/" -e "s/^quiet_minutes = .*/quiet_minutes = $3/" "$H/ezh-bench.base.toml" > "$H/ezh-bench.toml"
	printf '\n[new]\nmax_parallel = %s\n' "$2" >> "$H/ezh-bench.toml"
}

wait_fill() {
	i=0
	while pgrep -f -- "--repo $B pool fill" >/dev/null 2>&1 && [ $i -lt 600 ]; do sleep 1; i=$((i + 1)); done
}

worktrees() { git -C "$B" worktree list --porcelain | awk '/^worktree / {print $2}' | grep -v "^$B\$"; }

drain_pool() {
	wait_fill
	for w in $(worktrees | grep '/wk-pool-'); do git -C "$B" worktree remove --force "$w" >/dev/null 2>&1; done
	git -C "$B" worktree prune
}

clean() {
	wait_fill
	for w in $(worktrees | grep -v '/wk-template' | grep -v '/wk-pool-'); do
		git -C "$B" worktree remove --force "$w" >/dev/null 2>&1 || rm -rf "$w"
	done
	git -C "$B" worktree prune
	for br in $(git -C "$B" for-each-ref --format='%(refname:short)' refs/heads/wk/ refs/heads/bench/); do
		git -C "$B" branch -D "$br" >/dev/null 2>&1
	done
	wait_disk
}

wait_disk() {
	i=0
	while [ $i -lt 12 ]; do
		a=$(dfree); sleep 10; b=$(dfree)
		d=$((a - b)); [ $d -lt 0 ] && d=$((0 - d))
		[ $d -lt 51200 ] && return 0
		i=$((i + 1))
	done
}

# Record the start-of-run state; wait up to 5 minutes while the 1-minute load is above 4.
start_run() {
	RUN_FLAG=""
	i=0
	while [ "$(echo "$(load1) > 4" | bc -l)" = 1 ] && [ $i -lt 20 ]; do sleep 15; i=$((i + 1)); done
	[ "$(echo "$(load1) > 4" | bc -l)" = 1 ] && RUN_FLAG="load_high"
	RUN_L1=$(load1); RUN_L5=$(load5); RUN_MEM=$(memfree)
	RUN_AT=$(iso)
}

NEXTN=9001
next_n() { NEXTN=$((NEXTN + 1)); N=$NEXTN; }

# make_ws <way> <n>: prints the path; sets MK_EXIT
make_ws() {
	case "$1" in
	baseline)
		W="$B/.claude/worktrees/bench-$2"
		(
			git -C "$B" worktree add -q -b "bench/$2" "$W" main &&
				(cd "$W" && bun install --frozen-lockfile) &&
				for f in $BASELINE_COPIES; do cp "$B/$f" "$W/$f" || exit 1; done
		) >"$LOGS/make-$2.log" 2>&1
		MK_EXIT=$?
		;;
	wk_full)
		W=$("$WK" --repo "$B" new "$2" --full 2>"$LOGS/make-$2.log"); MK_EXIT=$?
		;;
	*)
		W=$("$WK" --repo "$B" new "$2" 2>"$LOGS/make-$2.log"); MK_EXIT=$?
		;;
	esac
}

prepare_way() {
	export WK_HOME="$H"
	case "$1" in
	wk_cache) drain_pool; cfg 0 2 60; export WK_HOME="$HC" ;;
	wk_cache_stale) drain_pool; cfg 0 2 60; export WK_HOME="$HS" ;;
	baseline | wk_template | wk_sparse | wk_full) drain_pool; cfg 0 2 60 ;;
	wk_mp10) drain_pool; cfg 0 10 60 ;;
	wk_pool | wk_pool_mp2)
		cfg 4 2 60; wait_fill
		"$WK" --repo "$B" pool fill >"$LOGS/pool-fill.log" 2>&1
		;;
	wk_cold)
		drain_pool; cfg 0 2 60
		git -C "$B" worktree remove --force "$B/.claude/worktrees/wk-template" >/dev/null 2>&1
		git -C "$B" worktree prune
		;;
	esac
}

ensure_template() {
	if ! worktrees | grep -q '/wk-template$'; then
		WK_HOME="$H" "$WK" --repo "$B" template refresh >"$LOGS/template.log" 2>&1
	fi
}

# cache_cfg <home> <template dir name> <follow_base 0|1>: the bench config with
# web/.next/cache added to clone_dirs and a template build step, pool empty, so every
# workspace clones the template. Every other value is the mini's, as in $H.
cache_cfg() {
	mkdir -p "$1"
	cp "$H/machine.toml" "$1/machine.toml"
	cp "$H/ezh-bench.slots.toml" "$1/ezh-bench.slots.toml"
	sed -e "s|^path = .*|path = \".claude/worktrees/$2\"|" \
		-e '/^clone_dirs = /s|\]$|, "web/.next/cache"]|' \
		-e 's/^sparse_size = .*/sparse_size = 0/' \
		-e '1s|.*|# Bench config for row 34: the mini config plus a cloned web/.next/cache.|' \
		"$H/ezh-bench.base.toml" | awk -v f="$3" '{print} /^path = / && f == 1 {print "follow_base = true"}' > "$1/ezh-bench.toml"
	printf '\n[new]\nmax_parallel = 2\n\n[[template.build]]\ndir = "web"\nrun = ["bun", "run", "build"]\n' >> "$1/ezh-bench.toml"
	grep -q '"web/.next/cache"\]$' "$1/ezh-bench.toml" || { echo "run.sh: clone_dirs edit failed in $1" >&2; exit 1; }
	WK_HOME="$1" "$WK" --repo "$B" config show 2>/dev/null | head -1 | grep -q '(found)' || { echo "run.sh: wk config not found under $1" >&2; exit 1; }
}

# stale_commit: the newest first-parent commit at least 24 hours older than HEAD whose
# bun.lock is HEAD's, else the commit that last changed bun.lock. A template with
# follow_base keeps the cache of its last full refresh, which ran at such a commit.
stale_commit() {
	ht=$(git -C "$B" log -1 --format=%ct HEAD)
	c=$(git -C "$B" rev-list -1 --first-parent --before=$((ht - 86400)) HEAD)
	if [ -z "$c" ] || [ "$(git -C "$B" rev-parse "$c:bun.lock")" != "$(git -C "$B" rev-parse HEAD:bun.lock)" ]; then
		c=$(git -C "$B" log -1 --format=%H HEAD -- bun.lock)
	fi
	echo "$c"
}

# ensure_cache_templates: wk-template-cache is built at HEAD. wk-template-stale is built at
# stale_commit, then moved to HEAD by the light refresh of a first wk new, which keeps its
# cache, as on a live template between two bun.lock changes.
ensure_cache_templates() {
	cache_cfg "$HC" wk-template-cache 0
	cache_cfg "$HS" wk-template-stale 1
	if ! worktrees | grep -q '/wk-template-cache$'; then
		WK_HOME="$HC" "$WK" --repo "$B" template refresh >"$LOGS/template-cache.log" 2>&1 || { echo "run.sh: cache template failed, see $LOGS/template-cache.log" >&2; exit 1; }
	fi
	if ! worktrees | grep -q '/wk-template-stale$'; then
		head=$(git -C "$B" rev-parse HEAD)
		old=$(stale_commit)
		git -C "$B" reset -q --hard "$old"
		WK_HOME="$HS" "$WK" --repo "$B" template refresh >"$LOGS/template-stale.log" 2>&1
		e=$?
		git -C "$B" reset -q --hard "$head"
		[ $e = 0 ] || { echo "run.sh: stale template failed, see $LOGS/template-stale.log" >&2; exit 1; }
		WK_HOME="$HS" "$WK" --repo "$B" new 9000 >"$LOGS/template-stale-light.log" 2>&1 || { echo "run.sh: light refresh failed" >&2; exit 1; }
		grep -q 'without a build' "$LOGS/template-stale-light.log" || { echo "run.sh: the stale template did not take a light refresh" >&2; exit 1; }
		age=$(( ($(git -C "$B" log -1 --format=%ct "$head") - $(git -C "$B" log -1 --format=%ct "$old")) / 3600 ))
		echo "cache_from=$(git -C "$B" rev-parse --short=12 "$old");behind=$(git -C "$B" rev-list --count "$old..$head");age_h=$age" > "$HS/stale-from"
		clean
	fi
	STALE_FROM=$(cat "$HS/stale-from")
}

# timed <way> <run> <step> <dir> <cmd...>
timed() {
	tw=$1; tr=$2; ts=$3; td=$4; shift 4
	dfb=$(dfree); s=$(now); at=$(iso)
	(cd "$td" && "$@") >"$LOGS/$SCENARIO-$tw-$tr-$ts.log" 2>&1
	e=$?
	t=$(now); dfa=$(dfree)
	row "$tw" "$tr" "$ts" "$(sub "$t" "$s")" "$dfb" "$dfa" "$e" "$at" "$RUN_FLAG"
}

scenario_A() {
	ensure_template
	for r in $(runs 5); do
		for way in baseline wk_template wk_pool; do
			prepare_way "$way"; start_run; next_n
			dfb=$(dfree); s=$(now)
			make_ws "$way" "$N"
			t=$(now); dfa=$(dfree)
			fl=$RUN_FLAG; [ "$r" = 1 ] && fl="${fl:+$fl;}first_run"
			row "$way" "$r" ready "$(sub "$t" "$s")" "$dfb" "$dfa" "$MK_EXIT" "$RUN_AT" "$fl"
			[ "$way" = wk_pool ] && wait_fill
			RUN_FLAG=$fl
			timed "$way" "$r" tsc "$W/web" bunx tsc --noEmit
			timed "$way" "$r" build "$W/web" bun run build
			clean
		done
	done
	for r in $(runs 3); do
		prepare_way wk_cold; start_run; next_n
		dfb=$(dfree); s=$(now)
		make_ws wk_cold "$N"
		t=$(now); dfa=$(dfree)
		row wk_cold "$r" ready "$(sub "$t" "$s")" "$dfb" "$dfa" "$MK_EXIT" "$RUN_AT" "$RUN_FLAG"
		timed wk_cold "$r" tsc "$W/web" bunx tsc --noEmit
		timed wk_cold "$r" build "$W/web" bun run build
		clean
	done
}

# Row 35. Scenario A's template and pool arms interleaved, 12 rounds, the pool refilled before
# every pool run as in scenario A. The pool arm records the claimed slot's age in seconds at the
# claim, from the made_at of its marker, copied before the claim removes it.
scenario_A_pool() {
	ensure_template
	snap="$BENCH_DIR/slot-markers"
	for r in $(runs 12); do
		for way in wk_template wk_pool; do
			prepare_way "$way"; start_run; next_n
			SLOT_AGE=""
			if [ "$way" = wk_pool ]; then
				rm -rf "$snap"; mkdir -p "$snap"
				for m in "$B"/.git/worktrees/*/wk-pool; do
					[ -f "$m" ] && cp "$m" "$snap/$(basename "$(dirname "$m")")"
				done
			fi
			dfb=$(dfree); s=$(now)
			make_ws "$way" "$N"
			t=$(now); dfa=$(dfree)
			fl=$RUN_FLAG; [ "$r" = 1 ] && fl="${fl:+$fl;}first_run"
			if [ "$way" = wk_pool ]; then
				gd=$(sed -n 's/^gitdir: //p' "$W/.git" 2>/dev/null)
				if grep -q 'claim pool slot' "$LOGS/make-$N.log" && [ -f "$snap/$(basename "$gd")" ]; then
					SLOT_AGE=$(slot_age "$snap/$(basename "$gd")" "$s")
				else
					fl="${fl:+$fl;}no_claim"
				fi
			fi
			row "$way" "$r" ready "$(sub "$t" "$s")" "$dfb" "$dfa" "$MK_EXIT" "$RUN_AT" "$fl"
			if [ "$way" = wk_pool ]; then
				ws=$(now); wait_fill
				fl="${fl:+$fl;}fill_wait=$(sub "$(now)" "$ws")"
			fi
			RUN_FLAG=$fl
			timed "$way" "$r" tsc "$W/web" bunx tsc --noEmit
			timed "$way" "$r" build "$W/web" bun run build
			clean
		done
	done
	SLOT_AGE=""
}

# slot_age <marker copy> <epoch>: seconds from the slot's made_at to the epoch.
slot_age() {
	python3 -I - "$1" "$2" <<'PY'
import datetime, json, re, sys
made = json.load(open(sys.argv[1]))["made_at"]
m = re.match(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:\d\d)$", made)
t = datetime.datetime.fromisoformat(m.group(1) + (m.group(2) or "")[:7] + ("+00:00" if m.group(3) == "Z" else m.group(3)))
print(f"{float(sys.argv[2]) - t.timestamp():.1f}")
PY
}

# Row 34. Scenario A's three arms interleaved with two arms that clone web/.next/cache from a
# template that builds, then one set of 10 for the disk cost, with and without the clone.
scenario_A_cache() {
	ensure_template
	ensure_cache_templates
	export WK_HOME="$H"
	RUN_AT=$(iso)
	for t in wk-template wk-template-cache wk-template-stale; do
		kb=$(du -sk "$B/.claude/worktrees/$t/web/.next/cache" 2>/dev/null | awk '{print $1}')
		row template "" "cache_kb_$t" "" "" "" 0 "$RUN_AT" "du_kb=${kb:-0}"
	done
	for r in $(runs 5); do
		for way in baseline wk_template wk_pool wk_cache wk_cache_stale; do
			prepare_way "$way"; start_run; next_n
			dfb=$(dfree); s=$(now)
			make_ws "$way" "$N"
			t=$(now); dfa=$(dfree)
			fl=$RUN_FLAG; [ "$r" = 1 ] && fl="${fl:+$fl;}first_run"
			[ "$way" = wk_cache_stale ] && fl="${fl:+$fl;}$STALE_FROM"
			row "$way" "$r" ready "$(sub "$t" "$s")" "$dfb" "$dfa" "$MK_EXIT" "$RUN_AT" "$fl"
			[ "$way" = wk_pool ] && wait_fill
			RUN_FLAG=$fl
			timed "$way" "$r" tsc "$W/web" bunx tsc --noEmit
			timed "$way" "$r" build "$W/web" bun run build
			clean
		done
	done
	for way in wk_cache wk_template; do disk_set "$way"; done
	export WK_HOME="$H"
}

# disk_set <way>: scenario B's df method for one set of 10 workspaces, then one build in each,
# then the cache removed as trim_after would remove it after a slotted build.
disk_set() {
	way=$1
	prepare_way "$way"; clean; start_run
	d0=$(dfree); sleep 60; d1=$(dfree)
	ws=""; fails=0; s=$(now)
	for k in 1 2 3 4 5 6 7 8 9 10; do
		next_n; make_ws "$way" "$N"; [ "$MK_EXIT" = 0 ] || fails=$((fails + 1))
		ws="$ws $W"
	done
	t=$(now); wait_disk; d2=$(dfree)
	bf=0; k=0; s2=$(now)
	for w in $ws; do
		k=$((k + 1))
		(cd "$w/web" && bun run build) >"$LOGS/disk-$way-$k.log" 2>&1 || bf=$((bf + 1))
	done
	t2=$(now); wait_disk; d3=$(dfree)
	for w in $ws; do rm -rf "$w/web/.next/cache"; done
	wait_disk; d4=$(dfree)
	row "$way" 1 disk_drift 60 "$d0" "$d1" 0 "$RUN_AT" "$RUN_FLAG"
	row "$way" 1 disk_make10 "$(sub "$t" "$s")" "$d1" "$d2" "$fails" "$RUN_AT" "$RUN_FLAG"
	row "$way" 1 disk_build10 "$(sub "$t2" "$s2")" "$d2" "$d3" "$bf" "$RUN_AT" "$RUN_FLAG"
	row "$way" 1 disk_trim10 "" "$d3" "$d4" 0 "$RUN_AT" "$RUN_FLAG"
	clean
}

scenario_B() {
	ensure_template
	for r in $(runs 3); do
		for way in baseline wk_sparse wk_full; do
			attempt=1
			while [ $attempt -le 3 ]; do
				prepare_way "$way"; clean; start_run
				d0=$(dfree); sleep 60; d1=$(dfree)
				s=$(now); fails=0
				for k in 1 2 3 4 5 6 7 8 9 10; do
					next_n; make_ws "$way" "$N"; [ "$MK_EXIT" = 0 ] || fails=$((fails + 1))
				done
				t=$(now); sleep 10; d2=$(dfree)
				drift=$((d0 - d1)); [ $drift -lt 0 ] && drift=$((0 - drift))
				used=$((d1 - d2))
				fl=$RUN_FLAG
				if [ $drift -gt $used ] && [ $attempt -lt 3 ]; then fl="${fl:+$fl;}drift_rerun"; fi
				row "$way" "$r" drift 60 "$d0" "$d1" 0 "$RUN_AT" "attempt=$attempt${fl:+;$fl}"
				row "$way" "$r" make10 "$(sub "$t" "$s")" "$d1" "$d2" "$fails" "$RUN_AT" "attempt=$attempt${fl:+;$fl}"
				clean
				case "$fl" in *drift_rerun*) attempt=$((attempt + 1)) ;; *) break ;; esac
			done
		done
	done
}

scenario_C() {
	ensure_template
	for r in $(runs 5); do
		for way in baseline wk_mp2 wk_pool_mp2 wk_mp10; do
			case "$way" in wk_mp2) prepare_way wk_template ;; *) prepare_way "$way" ;; esac
			start_run
			jobs_dir="$LOGS/C-$way-$r"; rm -rf "$jobs_dir"; mkdir -p "$jobs_dir"
			base=$NEXTN; NEXTN=$((NEXTN + 10))
			s=$(now); dfb=$(dfree)
			for k in 1 2 3 4 5 6 7 8 9 10; do
				n=$((base + k))
				(
					js=$(now)
					make_ws "$way" "$n"
					echo "$js $(now) $MK_EXIT" > "$jobs_dir/$k"
				) &
			done
			wait
			t=$(now); dfa=$(dfree)
			for k in 1 2 3 4 5 6 7 8 9 10; do
				read -r js je je_exit < "$jobs_dir/$k"
				row "$way" "$r" "job$k" "$(sub "$je" "$js")" "" "" "$je_exit" "$RUN_AT" "start_offset=$(sub "$js" "$s")"
			done
			row "$way" "$r" wall "$(sub "$t" "$s")" "$dfb" "$dfa" 0 "$RUN_AT" "$RUN_FLAG"
			clean
		done
	done
}

sampler() {
	out="$DATA/D-samples.csv"
	[ -f "$out" ] || echo "way,run,t,free_mb,swap_mb,mem_free_pct,load1" > "$out"
	t0=$1; way=$2; r=$3; stopf=$4; donef=$5
	ps_=$(sysctl -n hw.pagesize)
	while [ ! -f "$donef" ]; do
		fm=$(vm_stat | awk -v p="$ps_" '/Pages free/ {f=$3} /Pages inactive/ {i=$3} /Pages speculative/ {s=$3} END {gsub("\\.","",f); gsub("\\.","",i); gsub("\\.","",s); printf "%d", (f+i+s)*p/1048576}')
		sw=$(sysctl -n vm.swapusage | awk '{for (i=1;i<=NF;i++) if ($i=="used") {v=$(i+2); sub("M","",v); print v}}')
		mp=$(memfree)
		echo "$way,$r,$(sub "$(now)" "$t0"),$fm,$sw,$mp,$(load1)" >> "$out"
		if [ "$(echo "$sw > 4096" | bc -l)" = 1 ] || [ "${mp:-100}" -lt 15 ]; then touch "$stopf"; fi
		sleep 1
	done
}

scenario_D() {
	ensure_template; prepare_way wk_template; clean
	ws=""
	for k in 1 2 3 4 5 6; do next_n; make_ws wk_template "$N"; ws="$ws $W"; done
	for r in $(runs 3); do
		for way in plain slotted; do
			for w in $ws; do rm -rf "$w/web/.next"; done
			wait_disk; start_run
			jd="$LOGS/D-$way-$r"; rm -rf "$jd"; mkdir -p "$jd"
			s=$(now)
			sampler "$s" "$way" "$r" "$jd/stop" "$jd/done" &
			spid=$!
			k=0
			for w in $ws; do
				k=$((k + 1))
				perl -e 'setpgrp(0,0); exec @ARGV' sh "$HERE/run.sh" --build-job "$way" "$w/web" "$jd/$k" &
				echo $! >> "$jd/pids"
			done
			stopped=""
			while [ "$(ls "$jd" | grep -cE '^[0-9]+$')" -lt 6 ]; do
				if [ -f "$jd/stop" ]; then
					stopped="stopped"
					for p in $(cat "$jd/pids"); do kill -TERM -- "-$p" 2>/dev/null; done
					sleep 5
					for p in $(cat "$jd/pids"); do kill -KILL -- "-$p" 2>/dev/null; done
					break
				fi
				sleep 1
			done
			wait_jobs=0
			while [ "$(ls "$jd" | grep -cE '^[0-9]+$')" -lt 6 ] && [ $wait_jobs -lt 30 ]; do sleep 1; wait_jobs=$((wait_jobs + 1)); done
			t=$(now); touch "$jd/done"; wait "$spid" 2>/dev/null
			for k in 1 2 3 4 5 6; do
				if [ -f "$jd/$k" ]; then
					read -r js je je_exit < "$jd/$k"
					row "$way" "$r" "build$k" "$(sub "$je" "$js")" "" "" "$je_exit" "$RUN_AT" "start_offset=$(sub "$js" "$s")${stopped:+;$stopped}"
				else
					row "$way" "$r" "build$k" "" "" "" "killed" "$RUN_AT" "$stopped"
				fi
			done
			fl=$RUN_FLAG; [ -n "$stopped" ] && fl="${fl:+$fl;}stopped"
			row "$way" "$r" wall "$(sub "$t" "$s")" "" "" 0 "$RUN_AT" "$fl"
		done
	done
	clean
}

scenario_E() {
	ensure_template
	# A token per invocation keeps the file names new when the clone already holds an earlier run's files.
	tok=$(date +%s)
	out="$DATA/E-verdicts.csv"
	[ -f "$out" ] || echo "rep,row,group,expected,verdict,held,reasons,dir_gone,branch_gone,kept_work_intact,match" > "$out"
	for r in $(runs 3); do
		prepare_way wk_template; cfg 0 2 1; clean; start_run
		groups=""
		for g in merged merged merged merged dirty_tracked dirty_tracked dirty_untracked dirty_untracked unmerged unmerged unmerged unmerged held held held_differs held_differs; do
			next_n; make_ws wk_template "$N"
			[ "$MK_EXIT" = 0 ] || echo "run.sh: wk new $N failed" >&2
			groups="$groups $N:$g"
		done
		hk=0
		for ng in $groups; do
			n=${ng%%:*}; g=${ng#*:}; w="$B/.claude/worktrees/wk-$n"
			case "$g" in
			merged)
				echo "bench $n" > "$w/bench-$tok-merged-$n.txt"
				git -C "$w" add "bench-$tok-merged-$n.txt" && git -C "$w" commit -q -m "bench $n"
				git -C "$B" merge -q --no-edit "wk/$n"
				;;
			dirty_tracked) echo "bench $n" >> "$w/README.md" ;;
			dirty_untracked) echo "bench $n" > "$w/bench-$tok-untracked-$n.txt" ;;
			unmerged)
				echo "bench $n" > "$w/bench-$tok-unmerged-$n.txt"
				git -C "$w" add "bench-$tok-unmerged-$n.txt" && git -C "$w" commit -q -m "bench $n"
				;;
			esac
		done
		for ng in $groups; do
			n=${ng%%:*}; g=${ng#*:}
			case "$g" in held | held_differs)
				hk=$((hk + 1)); echo "held $r $hk" > "$B/bench-$tok-held-$r-$hk.txt"
				git -C "$B" add "bench-$tok-held-$r-$hk.txt"; git -C "$B" commit -q -m "bench held $r $hk"
				;;
			esac
		done
		hk=0
		for ng in $groups; do
			n=${ng%%:*}; g=${ng#*:}; w="$B/.claude/worktrees/wk-$n"
			case "$g" in
			held) hk=$((hk + 1)); echo "held $r $hk" > "$w/bench-$tok-held-$r-$hk.txt" ;;
			held_differs) hk=$((hk + 1)); echo "other bytes $r $hk" > "$w/bench-$tok-held-$r-$hk.txt" ;;
			esac
		done
		sleep 90
		timed gc "$r" dry "$B" "$WK" --repo "$B" gc
		"$WK" --repo "$B" gc --json > "$LOGS/E-$r.json" 2>"$LOGS/E-$r.json.err"
		timed gc "$r" apply "$B" "$WK" --repo "$B" gc --apply
		"$WK" --repo "$B" gc > "$LOGS/E-$r-after.txt" 2>&1
		for ng in $groups; do
			n=${ng%%:*}; g=${ng#*:}; w="$B/.claude/worktrees/wk-$n"
			case "$g" in merged | held) exp=removable ;; *) exp=kept ;; esac
			dg=no; [ -d "$w" ] || dg=yes
			bg=no; git -C "$B" rev-parse -q --verify "refs/heads/wk/$n" >/dev/null || bg=yes
			intact=n/a
			case "$g" in
			dirty_tracked) intact=no; grep -q "bench $n" "$w/README.md" 2>/dev/null && intact=yes ;;
			dirty_untracked) intact=no; [ -f "$w/bench-$tok-untracked-$n.txt" ] && intact=yes ;;
			unmerged) intact=no; git -C "$B" cat-file -e "wk/$n:bench-$tok-unmerged-$n.txt" 2>/dev/null && intact=yes ;;
			held_differs) intact=no; grep -q "other bytes" "$w"/bench-$tok-held-*.txt 2>/dev/null && intact=yes ;;
			esac
			python3 -I - "$LOGS/E-$r.json" "$w" "$r" "$n" "$g" "$exp" "$dg" "$bg" "$intact" >> "$out" <<'PY'
import json, sys, csv
path, w, r, n, g, exp, dg, bg, intact = sys.argv[1:]
doc = json.load(open(path))
item = next((i for i in doc["worktrees"] if i["path"].rstrip("/").endswith(w.split("/.claude/")[1])), None)
verdict = item["verdict"] if item else "missing"
held = item.get("held", 0) if item else 0
reasons = "; ".join(item.get("reasons") or []) if item else ""
ok = verdict.startswith(exp) and ((exp == "removable") == (dg == "yes")) and intact in ("yes", "n/a")
csv.writer(sys.stdout, lineterminator="\n").writerow([r, n, g, exp, verdict, held, reasons, dg, bg, intact, "yes" if ok else "no"])
PY
		done
		clean
	done
}

scenario_F() {
	mkdir -p "$BENCH_DIR/logs-copy"
	cp "$HOME/.config/personal-config/completion-gate.log" "$BENCH_DIR/logs-copy/completion-gate.log"
	cp "$HOME/.wk/slots/runs.log" "$BENCH_DIR/logs-copy/runs.log"
	python3 -I - "$BENCH_DIR/logs-copy/completion-gate.log" "$DATA/F.csv" <<'PY'
import sys, re, csv, datetime, collections
src, out = sys.argv[1:]
stops = []
for line in open(src, errors="replace"):
    m = re.match(r"(\S+Z) .*\bresult=(\S+) ran=(\S+)", line)
    if not m:
        continue
    t = datetime.datetime.strptime(m.group(1), "%Y-%m-%dT%H:%M:%SZ")
    stops.append((t, m.group(3), m.group(2)))
stops.sort()
by_day = collections.OrderedDict()
for i, (t, folder, res) in enumerate(stops):
    d = by_day.setdefault(t.date().isoformat(), {"stops": 0, "folders": set(), "pairs": 0, "with_neighbor": set()})
    d["stops"] += 1
    d["folders"].add(folder)
    for j in range(i + 1, len(stops)):
        t2, f2, _ = stops[j]
        if (t2 - t).total_seconds() > 60:
            break
        if f2 != folder:
            d["pairs"] += 1
            d["with_neighbor"].update({i, j})
with open(out, "w") as f:
    w = csv.writer(f, lineterminator="\n")
    w.writerow(["scenario", "day_utc", "gate_stops", "folders", "pairs_within_60s_other_folder", "stops_with_such_a_neighbor"])
    for day, d in by_day.items():
        w.writerow(["F", day, d["stops"], len(d["folders"]), d["pairs"], len(d["with_neighbor"])])
PY
}

# machine_label: chip and memory, with no comma, so it fits one CSV field.
machine_label() { echo "$(sysctl -n machdep.cpu.brand_string) $(($(sysctl -n hw.memsize) / 1073741824)) GiB"; }

# set_heavy <n>: the heavy capacity in the scratch machine.toml only. Every other line, and
# min_free_mb, stays as the live file has it.
set_heavy() {
	awk -v n="$1" '/^\[/ {sec = $0} sec == "[slots.heavy]" && /^capacity = / {$0 = "capacity = " n} {print}' "$H/machine.toml" > "$H/machine.toml.new" &&
		mv "$H/machine.toml.new" "$H/machine.toml"
	grep -A1 '^\[slots.heavy\]' "$H/machine.toml" | grep -q "^capacity = $1\$" || { echo "run.sh: set_heavy $1 failed" >&2; exit 1; }
}

# rotate <k> <list...>: the list turned left k places, so each value runs first in some rounds.
rotate() {
	k=$1; shift
	n=$#; [ "$n" = 0 ] && return
	k=$((k % n))
	i=0; head=""; tail=""
	for v in "$@"; do
		if [ $i -lt $k ]; then head="$head $v"; else tail="$tail $v"; fi
		i=$((i + 1))
	done
	echo $tail $head
}

# Row 36. Bursts of wk new with an empty pool at several new.max_parallel values and burst
# sizes. Each round runs every burst size, and within it every value, in an order turned one
# place each round.
scenario_C_parallel() {
	ensure_template
	MACH=$(machine_label)
	EXTRA_HEAD="machine,burst,max_parallel"
	r=0
	for r in $(seq 1 "${C_RUNS:-10}"); do
		for size in ${C_BURSTS:-4 10}; do
			for mp in $(rotate $((r - 1)) ${C_MP:-2 4 6 10}); do
				drain_pool; cfg 0 "$mp" 60; clean
				start_run
				way="mp$mp"
				EXTRA_VALS="$MACH,$size,$mp"
				fl=$RUN_FLAG; [ "$r" = 1 ] && fl="${fl:+$fl;}first_run"
				jobs_dir="$LOGS/Cp-$size-$mp-$r"; rm -rf "$jobs_dir"; mkdir -p "$jobs_dir"
				base=$NEXTN; NEXTN=$((NEXTN + size))
				s=$(now); dfb=$(dfree)
				for k in $(seq 1 "$size"); do
					n=$((base + k))
					(
						js=$(now)
						make_ws wk_template "$n"
						cp "$LOGS/make-$n.log" "$jobs_dir/$k.log" 2>/dev/null
						echo "$js $(now) $MK_EXIT" > "$jobs_dir/$k"
					) &
				done
				wait
				t=$(now); dfa=$(dfree)
				for k in $(seq 1 "$size"); do
					read -r js je je_exit < "$jobs_dir/$k"
					row "$way" "$r" "job$k" "$(sub "$je" "$js")" "" "" "$je_exit" "$RUN_AT" "start_offset=$(sub "$js" "$s")${fl:+;$fl}"
				done
				row "$way" "$r" wall "$(sub "$t" "$s")" "$dfb" "$dfa" 0 "$RUN_AT" "$fl"
				clean
			done
		done
	done
	EXTRA_HEAD=""; EXTRA_VALS=""
}

# sampler_cap <t0> <way> <run> <stop file> <done file> <swap at start>: one sample a second into
# D-capacity-samples.csv; touches the stop file, with the reason in it, on the stop rule.
sampler_cap() {
	out="$DATA/D-capacity-samples.csv"
	[ -f "$out" ] || echo "machine,builds,way,run,t,free_mb,swap_mb,mem_free_pct,load1" > "$out"
	t0=$1; way=$2; r=$3; stopf=$4; donef=$5; sw0=$6
	ps_=$(sysctl -n hw.pagesize)
	while [ ! -f "$donef" ]; do
		fm=$(vm_stat | awk -v p="$ps_" '/Pages free/ {f=$3} /Pages inactive/ {i=$3} /Pages speculative/ {s=$3} END {gsub("\\.","",f); gsub("\\.","",i); gsub("\\.","",s); printf "%d", (f+i+s)*p/1048576}')
		sw=$(swap_mb)
		mp=$(memfree)
		echo "$MACH,$NB,$way,$r,$(sub "$(now)" "$t0"),$fm,$sw,$mp,$(load1)" >> "$out"
		why=""
		[ "$(echo "$sw > ${D_SWAP_MAX_MB:-4096}" | bc -l)" = 1 ] && why="swap_over_${D_SWAP_MAX_MB:-4096}"
		[ -n "${D_SWAP_GROW_MB:-}" ] && [ "$(echo "$sw - $sw0 > $D_SWAP_GROW_MB" | bc -l)" = 1 ] && why="swap_grew_over_$D_SWAP_GROW_MB"
		[ "${mp:-100}" -lt 15 ] && why="mem_free_under_15"
		[ -n "$why" ] && [ ! -f "$stopf" ] && echo "$why" > "$stopf"
		sleep 1
	done
}

swap_mb() { sysctl -n vm.swapusage | awk '{for (i=1;i<=NF;i++) if ($i=="used") {v=$(i+2); sub("M","",v); print v}}'; }

# preflight_cap: row 43. Reads swap used, the memory_pressure free percent and the largest
# resident process, prints the three numbers on stderr, and exits 1 with one line on stderr when
# a limit is passed. The row 36 run was lost to a state that was visible before it began.
preflight_cap() {
	pf_sw=$(swap_mb); pf_mp=$(memfree)
	pf_line=$(ps -axo rss=,comm= | sort -rn | head -1)
	pf_rss=$(echo "$pf_line" | awk '{print int($1/1024)}')
	pf_name=$(echo "$pf_line" | awk '{$1=""; sub(/^ /,""); print}')
	echo "run.sh: preflight swap_used_mb=$pf_sw mem_free_pct=$pf_mp largest_process_mb=$pf_rss ($pf_name)" >&2
	pf_why=""
	[ "$(echo "$pf_sw > ${D_PRE_SWAP_MAX_MB:-1024}" | bc -l)" = 1 ] && pf_why="swap used $pf_sw MB is over ${D_PRE_SWAP_MAX_MB:-1024} MB"
	[ "${pf_mp:-0}" -lt "${D_PRE_FREE_MIN_PCT:-50}" ] && pf_why="${pf_why:+$pf_why; }memory free ${pf_mp}% is under ${D_PRE_FREE_MIN_PCT:-50}%"
	[ "$pf_rss" -gt "${D_PRE_PROC_MAX_MB:-8192}" ] && pf_why="${pf_why:+$pf_why; }process $pf_name holds $pf_rss MB resident, over ${D_PRE_PROC_MAX_MB:-8192} MB"
	[ -z "$pf_why" ] || { echo "run.sh: preflight refused: $pf_why" >&2; exit 1; }
}

# Row 36. D_BUILDS cold web builds started together: plain, and through wk run --slot heavy at
# each capacity of D_CAPS. The arms run in an order turned one place each round. An arm that
# the stop rule stopped does not run again; its later rounds get one row marked skipped.
scenario_D_capacity() {
	NB=${D_BUILDS:-6}
	[ "$NB" -le 6 ] || { echo "run.sh: D_BUILDS is $NB; never more than 6" >&2; exit 1; }
	preflight_cap
	ensure_template; prepare_way wk_template; clean
	MACH=$(machine_label)
	EXTRA_HEAD="machine,builds,heavy_capacity"
	ws=""
	for k in $(seq 1 "$NB"); do next_n; make_ws wk_template "$N"; ws="$ws $W"; done
	arms="plain"
	for c in ${D_CAPS:-1 2 3 4 6}; do arms="$arms cap$c"; done
	stopped_arms=""
	for r in $(seq 1 "${D_RUNS:-3}"); do
		for arm in $(rotate $((r - 1)) $arms); do
			cap=""; mode=plain
			case "$arm" in cap*) cap=${arm#cap}; mode=slotted; set_heavy "$cap" ;; esac
			EXTRA_VALS="$MACH,$NB,$cap"
			case " $stopped_arms " in *" $arm "*)
				RUN_AT=$(iso); RUN_L1=$(load1); RUN_L5=$(load5); RUN_MEM=$(memfree)
				row "$arm" "$r" wall "" "" "" "" "$RUN_AT" "skipped_after_stop"
				continue
				;;
			esac
			for w in $ws; do rm -rf "$w/web/.next"; done
			wait_disk; start_run
			jd="$LOGS/Dc-$arm-$r"; rm -rf "$jd"; mkdir -p "$jd"
			sw0=$(swap_mb); s=$(now)
			sampler_cap "$s" "$arm" "$r" "$jd/stop" "$jd/done" "$sw0" &
			spid=$!
			k=0
			for w in $ws; do
				k=$((k + 1))
				perl -e 'setpgrp(0,0); exec @ARGV' sh "$HERE/run.sh" --build-job "$mode" "$w/web" "$jd/$k" &
				echo $! >> "$jd/pids"
			done
			stopped=""
			while [ "$(ls "$jd" | grep -cE '^[0-9]+$')" -lt "$NB" ]; do
				if [ -f "$jd/stop" ]; then
					stopped="stopped=$(cat "$jd/stop")"
					for p in $(cat "$jd/pids"); do kill -TERM -- "-$p" 2>/dev/null; done
					sleep 5
					for p in $(cat "$jd/pids"); do kill -KILL -- "-$p" 2>/dev/null; done
					stopped_arms="$stopped_arms $arm"
					break
				fi
				sleep 1
			done
			wait_jobs=0
			while [ "$(ls "$jd" | grep -cE '^[0-9]+$')" -lt "$NB" ] && [ $wait_jobs -lt 30 ]; do sleep 1; wait_jobs=$((wait_jobs + 1)); done
			t=$(now); touch "$jd/done"; wait "$spid" 2>/dev/null
			for k in $(seq 1 "$NB"); do
				if [ -f "$jd/$k" ]; then
					read -r js je je_exit < "$jd/$k"
					row "$arm" "$r" "build$k" "$(sub "$je" "$js")" "" "" "$je_exit" "$RUN_AT" "start_offset=$(sub "$js" "$s")${stopped:+;$stopped}"
				else
					row "$arm" "$r" "build$k" "" "" "" "killed" "$RUN_AT" "$stopped"
				fi
			done
			fl=$RUN_FLAG; [ -n "$stopped" ] && fl="${fl:+$fl;}$stopped"
			row "$arm" "$r" wall "$(sub "$t" "$s")" "" "" 0 "$RUN_AT" "$fl"
		done
	done
	EXTRA_HEAD=""; EXTRA_VALS=""
	clean
}

# Row 47. The gate cache. Its own WK_HOME, so the scratch gate-cache, runs.log and template of
# these scenarios are apart from the other scenarios'. The config is the bench config with no
# [[template.build]] and no cloned web/.next/cache, so no step of G starts a web build, and an
# empty pool, so every workspace comes from the template.
G_HOME="$BENCH_DIR/wkhome-g"
G_GATES=${G_GATES:-web|bunx tsc --noEmit;web|bun run lint}
G_EDIT=${G_EDIT:-web/app/layout.tsx}
G_STEPS="cold repeat edit revert"

g_cfg() {
	mkdir -p "$G_HOME/slots"
	sed "s|^dir = .*|dir = \"$G_HOME/slots\"|" "$HOME/.wk/machine.toml" > "$G_HOME/machine.toml"
	if [ -n "${G_CHECK_CAP:-}" ]; then
		awk -v n="$G_CHECK_CAP" '/^\[/ {sec = $0} sec == "[slots.check]" && /^capacity = / {$0 = "capacity = " n} {print}' "$G_HOME/machine.toml" > "$G_HOME/machine.toml.new" &&
			mv "$G_HOME/machine.toml.new" "$G_HOME/machine.toml"
	fi
	G_CAP=$(awk '/^\[/ {sec = $0} sec == "[slots.check]" && /^capacity = / {print $3}' "$G_HOME/machine.toml")
	[ -n "$G_CAP" ] || { echo "run.sh: no [slots.check] capacity in $G_HOME/machine.toml" >&2; exit 1; }
	[ -z "${G_CHECK_CAP:-}" ] || [ "$G_CAP" = "$G_CHECK_CAP" ] || { echo "run.sh: check capacity edit failed" >&2; exit 1; }
	cp "$H/ezh-bench.slots.toml" "$G_HOME/ezh-bench.slots.toml"
	grep -q '^cache = true' "$G_HOME/ezh-bench.slots.toml" || { echo "run.sh: the slots file caches no spelling" >&2; exit 1; }
	awk '/^\[\[template\.build\]\]/ {skip = 1; next} /^\[/ {skip = 0} !skip' "$H/ezh-bench.base.toml" |
		sed -e "s|^path = .*|path = \".claude/worktrees/wk-template-g\"|" \
			-e 's|, "web/.next/cache"||' \
			-e 's/^sparse_size = .*/sparse_size = 0/' \
			-e 's/^size = .*/size = 0/' \
			-e '1s|.*|# Bench config for row 47: the mini config with no template build and no cloned web/.next/cache.|' > "$G_HOME/ezh-bench.toml"
	! grep -v '^ *#' "$G_HOME/ezh-bench.toml" | grep -q 'template\.build\|web/\.next/cache' || { echo "run.sh: template build edit failed in $G_HOME" >&2; exit 1; }
	WK_HOME="$G_HOME" "$WK" --repo "$B" config show 2>/dev/null | head -1 | grep -q '(found)' || { echo "run.sh: wk config not found under $G_HOME" >&2; exit 1; }
	if ! worktrees | grep -q '/wk-template-g$'; then
		WK_HOME="$G_HOME" "$WK" --repo "$B" template refresh >"$LOGS/template-g.log" 2>&1 || { echo "run.sh: G template failed, see $LOGS/template-g.log" >&2; exit 1; }
	fi
	git -C "$B" cat-file -e "HEAD:$G_EDIT" || { echo "run.sh: G_EDIT $G_EDIT is not tracked" >&2; exit 1; }
	MACH=$(machine_label)
	EXTRA_HEAD="machine,agents,agent,gate,start_offset_s,cached,log_wait_s,log_run_s,check_capacity"
	export WK_HOME="$G_HOME"
}

# g_ws <n>: a workspace from the G template; sets W.
g_ws() {
	W=$(WK_HOME="$G_HOME" "$WK" --repo "$B" new "$1" 2>"$LOGS/make-$1.log") || { echo "run.sh: wk new $1 failed, see $LOGS/make-$1.log" >&2; exit 1; }
}

# g_steps <arm> <workspace> <out file>: the four steps, each running every gate of G_GATES
# through wk run --slot check, one after another. Writes one line per gate run:
# step|gate|start|end|exit|cached|log wait|log run. The arm cache_off sets WK_RUN_NO_CACHE=1.
g_steps() {
	ga=$1; gw=$2; gout=$3; : > "$gout"; : > "$gout.log"
	for st in $G_STEPS; do
		case "$st" in
		edit) printf '\n// wk bench edit\n' >> "$gw/$G_EDIT" ;;
		revert) git -C "$gw" checkout -q -- "$G_EDIT" ;;
		esac
		old_ifs=$IFS; IFS=';'; set -f
		for g in $G_GATES; do
			IFS=$old_ifs
			gd=${g%%|*}; gc=${g#*|}
			gp="$gw/$gd"; [ "$gd" = . ] && gp=$gw
			js=$(now)
			if [ "$ga" = cache_off ]; then
				(cd "$gp" && WK_RUN_NO_CACHE=1 "$WK" run --slot check -- $gc) >>"$gout.log" 2>&1
			else
				(cd "$gp" && "$WK" run --slot check -- $gc) >>"$gout.log" 2>&1
			fi
			ge=$?; je=$(now)
			gl=$(grep -F "	dir=$gp	cmd=$gc" "$G_HOME/slots/runs.log" | tail -1)
			gcached=0; case "$gl" in *"	cached=1"*) gcached=1 ;; esac
			gwait=$(echo "$gl" | sed -n 's/.*	wait=\([0-9.]*\)s	.*/\1/p')
			grun=$(echo "$gl" | sed -n 's/.*	run=\([0-9.]*\)s	.*/\1/p')
			echo "$st|$gd: $gc|$js|$je|$ge|$gcached|$gwait|$grun" >> "$gout"
			IFS=';'
		done
		IFS=$old_ifs; set +f
	done
}

# g_rows <arm> <round> <out file> <t0 or empty> <agents> <agent> <flag>: one CSV row per line of
# g_steps; start_offset_s is the run's start from t0.
g_rows() {
	while IFS='|' read -r st gname js je ge gcached gwait grun; do
		off=""; [ -n "$4" ] && off=$(sub "$js" "$4")
		EXTRA_VALS="$MACH,$5,$6,$gname,$off,$gcached,$gwait,$grun,$G_CAP"
		row "$1" "$2" "$st" "$(sub "$je" "$js")" "" "" "$ge" "$RUN_AT" "$7"
	done < "$3"
}

# Scenario G: one agent's session in one workspace, cache on and cache off, interleaved, the
# arm that goes first turned each round. A new workspace for every arm of every round, so each
# cold step is a true first run in its directory.
scenario_G() {
	g_cfg
	for r in $(runs "${G_RUNS:-8}"); do
		for arm in $(rotate $((r - 1)) cache_off cache_on); do
			clean; next_n; g_ws "$N"
			start_run
			fl=$RUN_FLAG; [ "$r" = 1 ] && fl="${fl:+$fl;}first_run"
			g_steps "$arm" "$W" "$LOGS/G-$arm-$r"
			g_rows "$arm" "$r" "$LOGS/G-$arm-$r" "" 1 1 "$fl"
		done
	done
	clean
	EXTRA_HEAD=""; EXTRA_VALS=""
}

# Scenario G-queue: N agents, each in its own workspace, start the same session at the same
# moment through the check slot. The workspaces are made before the clock starts.
scenario_G_queue() {
	g_cfg
	for n in ${G_QUEUE_N:-4 8}; do
		for r in $(runs "${G_QUEUE_RUNS:-3}"); do
			for arm in $(rotate $((r - 1)) cache_off cache_on); do
				clean
				ws=""
				for k in $(seq 1 "$n"); do next_n; g_ws "$N"; ws="$ws $W"; done
				start_run
				fl=$RUN_FLAG; [ "$r" = 1 ] && fl="${fl:+$fl;}first_run"
				jd="$LOGS/Gq-$n-$arm-$r"; rm -rf "$jd"; mkdir -p "$jd"
				s=$(now)
				k=0
				for w in $ws; do
					k=$((k + 1))
					g_steps "$arm" "$w" "$jd/$k" &
				done
				wait
				t=$(now)
				for k in $(seq 1 "$n"); do g_rows "$arm" "$r" "$jd/$k" "$s" "$n" "$k" "$fl"; done
				EXTRA_VALS="$MACH,$n,,,,,,,$G_CAP"
				row "$arm" "$r" wall "$(sub "$t" "$s")" "" "" 0 "$RUN_AT" "$fl"
			done
		done
	done
	clean
	EXTRA_HEAD=""; EXTRA_VALS=""
}

# Scenario G-real: per day, the runs of the cached check spellings in the real runs.log, and the
# passes among them that repeat a pass of the same command in the same directory within 10
# minutes. The log is copied first and only the copy is read. Writes G-real.csv anew.
scenario_G_real() {
	mkdir -p "$BENCH_DIR/logs-copy"
	cp "${G_REAL_LOG:-$HOME/.wk/slots/runs.log}" "$BENCH_DIR/logs-copy/runs.log" || exit 1
	python3 -I - "$BENCH_DIR/logs-copy/runs.log" "$CFG_DIR/ezhomesteading.slots.toml" "$DATA/G-real.csv" \
		"${G_REAL_FROM:-2026-11-11}" "${G_REAL_REPO:-ezhomesteading}" "$(machine_label)" "$WKV" <<'PY'
import csv, datetime, sys, tomllib
log, slots, out, first, repo, machine, wkv = sys.argv[1:]
with open(slots, "rb") as f:
    entries = tomllib.load(f).get("slots", {}).get("match", [])
spellings = sorted(((e["spelling"].split(), e) for e in entries), key=lambda s: -len(s[0]))


def cached(cls, words):
    for sw, e in spellings:
        if words[: len(sw)] == sw:
            return bool(e.get("cache")) and e.get("class") == cls
    return False


def in_repo(d):
    return f"/{repo}/" in d + "/"


runs, hits = [], []
for line in open(log, errors="replace"):
    parts = line.rstrip("\n").split("\t")
    try:
        end = datetime.datetime.fromisoformat(parts[0])
        kv = dict(p.split("=", 1) for p in parts[1:] if "=" in p)
        run_s = float(kv["run"].rstrip("s"))
        wait_s = float(kv["wait"].rstrip("s"))
        d, cmd, cls, ex = kv["dir"], " ".join(kv["cmd"].split()), kv["class"], kv["exit"]
    except (ValueError, KeyError, IndexError):
        continue
    if end.date().isoformat() < first:
        continue
    r = {"end": end, "start": end - datetime.timedelta(seconds=run_s), "run": run_s, "wait": wait_s, "dir": d, "cmd": cmd, "exit": ex}
    r["queued"] = r["start"] - datetime.timedelta(seconds=wait_s)
    r["day"] = end.date().isoformat()
    r["ours"] = in_repo(d) and cached(cls, cmd.split())
    if kv.get("cached") == "1":
        r["saved"] = float(kv.get("saved", "0").rstrip("s"))
        hits.append(r)
    else:
        runs.append(r)

# A repeat: a pass issued within 10 minutes of the end of the last pass of the same command in
# the same directory, and not issued while that pass still ran. wk stats counts its repeats the
# same way, on every run; here the run before must be a pass too.
by_key = {}
for r in sorted(runs, key=lambda r: (r["queued"], r["start"], r["end"])):
    by_key.setdefault((r["dir"], r["cmd"]), []).append(r)
for rs in by_key.values():
    for a, b in zip(rs, rs[1:]):
        gap = (b["queued"] - a["end"]).total_seconds()
        b["repeat"] = a["exit"] == "0" and b["exit"] == "0" and 0 <= gap <= 600

days = {}
for r in runs:
    d = days.setdefault(r["day"], dict.fromkeys(("runs", "run_s", "repeats", "repeat_s", "all_runs", "all_repeats", "all_repeat_s", "hits", "hit_saved_s"), 0))
    d["all_runs"] += 1
    if r.get("repeat"):
        d["all_repeats"] += 1
        d["all_repeat_s"] += r["run"]
    if r["ours"]:
        d["runs"] += 1
        d["run_s"] += r["run"]
        if r.get("repeat"):
            d["repeats"] += 1
            d["repeat_s"] += r["run"]
for h in hits:
    if in_repo(h["dir"]):
        d = days.setdefault(h["day"], dict.fromkeys(("runs", "run_s", "repeats", "repeat_s", "all_runs", "all_repeats", "all_repeat_s", "hits", "hit_saved_s"), 0))
        d["hits"] += 1
        d["hit_saved_s"] += h["saved"]
if not days:
    sys.exit("run.sh: no runs in the log from " + first)
day = datetime.date.fromisoformat(first)
last = max(datetime.date.fromisoformat(max(days)), datetime.date.today())
with open(out, "w") as f:
    w = csv.writer(f, lineterminator="\n")
    w.writerow(["scenario", "day", "runs", "run_s", "repeat_runs", "repeat_s", "hits", "hit_saved_s", "all_runs", "all_repeat_runs", "all_repeat_s", "repo", "machine", "wk_version", "read_at"])
    read_at = datetime.datetime.now().astimezone().isoformat(timespec="seconds")
    while day <= last:
        d = days.get(day.isoformat(), dict.fromkeys(("runs", "run_s", "repeats", "repeat_s", "all_runs", "all_repeats", "all_repeat_s", "hits", "hit_saved_s"), 0))
        w.writerow(["G-real", day.isoformat(), d["runs"], f"{d['run_s']:.1f}", d["repeats"], f"{d['repeat_s']:.1f}", d["hits"], f"{d['hit_saved_s']:.1f}",
                    d["all_runs"], d["all_repeats"], f"{d['all_repeat_s']:.1f}", repo, machine, wkv, read_at])
        day += datetime.timedelta(days=1)
PY
}

setup
"scenario_$(echo "$SCENARIO" | tr - _)"
