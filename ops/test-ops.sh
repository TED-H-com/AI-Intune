#!/usr/bin/env bash

set -uo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
DEADMAN="$ROOT/ops/deadman.sh"
CHECK_METRICS="$ROOT/ops/check-metrics.sh"
UPGRADE_HUB="$ROOT/ops/upgrade-hub.sh"
INSTALL_HUB="$ROOT/ops/install-hub.sh"
STAGE_HUB_UNIT="$ROOT/ops/stage-hub-unit.sh"
SAFE_UPGRADE_LOCK="$ROOT/ops/safe-upgrade-lock.sh"
INSTALL_AGENT="$ROOT/ops/install-agent.sh"
INSTALL_AGENT_MACOS="$ROOT/ops/install-agent-macos.sh"
INSTALL_AGENT_WINDOWS="$ROOT/ops/install-agent-windows.ps1"
AGENT_TASK_XML="$ROOT/ops/clawctl-agent.task.xml"
BUILD_AGENT_BUNDLES="$ROOT/ops/build-agent-bundles.sh"
PUBLISH_AGENT_BUNDLES="$ROOT/ops/publish-agent-bundles.sh"
AGENT_BUNDLE_LAYOUT="$ROOT/ops/agent-bundle-layout.txt"
UPGRADE_AGENT="$ROOT/ops/upgrade-agent.sh"
AGENT_UNIT="$ROOT/ops/clawctl-agent.service"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

passed=0
failed=0
output=''
rc=0

# ⚠ 真告警在沒有通知指令時會寫 syslog；測試不該拿開發機當沙盒。
mkdir -p "$TMP/bin"
printf '#!/usr/bin/env bash\nexit 0\n' >"$TMP/bin/logger"
chmod +x "$TMP/bin/logger"

run() {
	if output=$("$@" 2>&1); then
		rc=0
	else
		rc=$?
	fi
}

pass() {
	passed=$((passed + 1))
	printf 'ok - %s\n' "$1"
}

fail() {
	failed=$((failed + 1))
	printf 'not ok - %s\n' "$1"
	printf '  exit: %s\n' "$rc"
	if [ -n "$output" ]; then
		printf '  output: %s\n' "$output"
	else
		printf '  output: <empty>\n'
	fi
}

expect() {
	local name=$1 expected_rc=$2
	shift 2
	if [ "$rc" -eq "$expected_rc" ] && "$@"; then
		pass "$name"
	else
		fail "$name"
	fi
}

is_silent() {
	[ -z "$output" ]
}

has() {
	case "$output" in
	*"$1"*) return 0 ;;
	*) return 1 ;;
	esac
}

lacks() {
	! has "$1"
}

has_both() {
	has "$1" && has "$2"
}

appears_before() {
	local first=$1 second=$2 file=$3
	awk -v first="$first" -v second="$second" '
		index($0, first) && first_at == 0 { first_at = NR }
		index($0, second) && second_at == 0 { second_at = NR }
		END { exit !(first_at > 0 && second_at > 0 && first_at < second_at) }
	' "$file"
}

appears_before_last() {
	local first=$1 second=$2 file=$3
	awk -v first="$first" -v second="$second" '
		index($0, first) && first_at == 0 { first_at = NR }
		index($0, second) { second_at = NR }
		END { exit !(first_at > 0 && second_at > 0 && first_at < second_at) }
	' "$file"
}

appears_in_order3() {
	local first=$1 second=$2 third=$3 file=$4
	awk -v first="$first" -v second="$second" -v third="$third" '
		stage == 0 && index($0, first) { stage = 1; next }
		stage == 1 && index($0, second) { stage = 2; next }
		stage == 2 && index($0, third) { stage = 3; exit }
		END { exit !(stage == 3) }
	' "$file"
}

function_body_has() {
	local name=$1 needle=$2 file=$3 body
	body="$(sed -n "/^${name}() {$/,/^}$/p" "$file")"
	[[ -n "$body" && "$body" == *"$needle"* ]]
}

function_body_lacks() {
	local name=$1 needle=$2 file=$3 body
	body="$(sed -n "/^${name}() {$/,/^}$/p" "$file")"
	[[ -n "$body" && "$body" != *"$needle"* ]]
}

function_body_appears_in_order3() {
	local name=$1 first=$2 second=$3 third=$4 file=$5 body
	body="$(sed -n "/^${name}() {$/,/^}$/p" "$file")"
	awk -v first="$first" -v second="$second" -v third="$third" '
		stage == 0 && index($0, first) { stage = 1; next }
		stage == 1 && index($0, second) { stage = 2; next }
		stage == 2 && index($0, third) { stage = 3; exit }
		END { exit !(stage == 3) }
	' <<<"$body"
}

# Run only upgrade-hub's verify() against deterministic command doubles. This
# exercises HTTP status/body, process ownership and restart gates without
# stopping the developer's real user service.
verify_fixture() {
	local metrics_code=$1 metrics_body=$2 optional=$3
	local health_code=${4:-200} health_body=${5:-alive}
	local home_code=${6:-200} home_body=${7:-'<html></html>'}
	local unit_active=${8:-1} restarts=${9:-0}
	local process_names=${10:-clawctl-hub}
	local writer_lock_rc=${11:-75}
	local verify_source process_count_source
	verify_source="$(sed -n '/^verify() {$/,/^}$/p' "$UPGRADE_HUB")"
	process_count_source="$(sed -n '/^hub_process_count() {$/,/^}$/p' "$UPGRADE_HUB")"
	process_count_source="${process_count_source/local proc_root=\"\/proc\"/local proc_root=\"$TMP\/empty-proc\"}"
	(
		URL=http://hub.invalid
		UNIT=clawctl-hub.service
		FAKE_METRICS_CODE=$metrics_code
		FAKE_METRICS_BODY=$metrics_body
		FAKE_HEALTH_CODE=$health_code
		FAKE_HEALTH_BODY=$health_body
		FAKE_HOME_CODE=$home_code
		FAKE_HOME_BODY=$home_body
		FAKE_UNIT_ACTIVE=$unit_active
		FAKE_RESTARTS=$restarts
		FAKE_PROCESS_NAMES=$process_names
		FAKE_WRITER_LOCK_RC=$writer_lock_rc
		WRITER_LOCK=/private/clawctl.sqlite.writer.lock
		ps() {
			local fake_pid=100 process_name
			while IFS= read -r process_name; do
				[[ -n "$process_name" ]] || continue
				printf '%s %s\n' "$fake_pid" "$process_name"
				fake_pid=$((fake_pid + 1))
			done <<<"$FAKE_PROCESS_NAMES"
		}
		systemctl() {
			if [[ "$*" == *' is-active '* ]]; then
				[[ $FAKE_UNIT_ACTIVE == 1 ]]
				return
			fi
			if [[ "$*" == *' show '* ]]; then
				printf '%s\n' "$FAKE_RESTARTS"
				return
			fi
			return 0
		}
		curl() {
			local output_file='' write_code=0 url='' arg
			while [[ $# -gt 0 ]]; do
				arg=$1
				shift
				case "$arg" in
				-o) output_file=$1; shift ;;
				-w) write_code=1; shift ;;
				http://*) url=$arg ;;
				esac
			done
			local code body
			case "$url" in
			*/healthz) code=$FAKE_HEALTH_CODE; body=$FAKE_HEALTH_BODY ;;
			*/metrics) code=$FAKE_METRICS_CODE; body=$FAKE_METRICS_BODY ;;
			*/) code=$FAKE_HOME_CODE; body=$FAKE_HOME_BODY ;;
			*) return 2 ;;
			esac
			if [[ -n "$output_file" ]]; then
				printf '%s' "$body" >"$output_file"
			else
				printf '%s' "$body"
			fi
			if [[ $write_code == 1 ]]; then
				printf '%s' "$code"
			fi
			return 0
		}
		acquire_writer_lock() {
			if [[ $FAKE_WRITER_LOCK_RC -eq 0 ]]; then
				WRITER_LOCK_FD=99
				return 0
			fi
			return "$FAKE_WRITER_LOCK_RC"
		}
		release_writer_lock() { unset WRITER_LOCK_FD; }
		eval "$process_count_source"
		eval "$verify_source"
		verify new-version "$optional"
	)
}

drain_fixture() {
	local process_names=$1 process_count_source drain_source
	process_count_source="$(sed -n '/^hub_process_count() {$/,/^}$/p' "$UPGRADE_HUB")"
	process_count_source="${process_count_source/local proc_root=\"\/proc\"/local proc_root=\"$TMP\/empty-proc\"}"
	drain_source="$(sed -n '/^assert_no_hub_process() {$/,/^}$/p' "$UPGRADE_HUB")"
	(
		UNIT=clawctl-hub.service
		FAKE_PROCESS_NAMES=$process_names
		ps() {
			local fake_pid=100 process_name
			while IFS= read -r process_name; do
				[[ -n "$process_name" ]] || continue
				printf '%s %s\n' "$fake_pid" "$process_name"
				fake_pid=$((fake_pid + 1))
			done <<<"$FAKE_PROCESS_NAMES"
		}
		systemctl() { return 1; }
		eval "$process_count_source"
		eval "$drain_source"
		assert_no_hub_process
	)
}

binary_restore_fixture() {
	local mode=$1 fixture fail_source restore_source dormant_source stage_source cleanup_source sync_source
	fixture="$(mktemp -d "$TMP/binary-restore-${mode}.XXXXXX")"
	fail_source="$(sed -n '/^fail_closed_binary_restore() {$/,/^}$/p' "$UPGRADE_HUB")"
	restore_source="$(sed -n '/^restore_verified_binary() {$/,/^restore_binary_after_snapshot_failure() {$/p' "$UPGRADE_HUB" | sed '$d')"
	dormant_source="$(sed -n '/^make_dormant_binary_non_executable() {$/,/^}$/p' "$UPGRADE_HUB")"
	stage_source="$(sed -n '/^stage_executable_probe() {$/,/^}$/p' "$UPGRADE_HUB")"
	cleanup_source="$(sed -n '/^cleanup_staged_binary_probes() {$/,/^}$/p' "$UPGRADE_HUB")"
	sync_source="$(sed -n '/^durably_sync_path() {$/,/^}$/p' "$UPGRADE_HUB")"
	(
		BIN="$fixture/clawctl-hub"
		STAGED_BINARY_PROBE_FDS=()
		local saved="$fixture/clawctl-hub.prev"
		printf '#!/usr/bin/env bash\nprintf "old-version\\n"\n' >"$BIN"
		chmod 0755 "$BIN"
		if [[ "$mode" != missing ]]; then
			printf '#!/usr/bin/env bash\nprintf "wanted-version\\n"\n' >"$saved"
			chmod 0755 "$saved"
		fi
		eval "$fail_source"
		eval "$cleanup_source"
		eval "$sync_source"
		eval "$dormant_source"
		eval "$stage_source"
		eval "$restore_source"
		assert_no_hub_process() { return 0; }
		if [[ "$mode" == install-failure ]]; then
			# This fixture targets the final atomic install.  The private-probe
			# primitive has its own structural assertions below, so make that
			# prerequisite deterministic here and fail only the publish copy.
			stage_executable_probe() {
				chmod 0700 -- "$1"
				printf -v "$2" '%s' "$1"
			}
			cleanup_staged_binary_probes() { :; }
			install() { return 73; }
		fi
		if restore_verified_binary "$saved" wanted-version; then
			return 1
		fi
		[[ "$("$BIN" version)" == old-version ]]
	)
}

private_probe_fixture() {
	local fixture dormant_source stage_source cleanup_source
	fixture="$(mktemp -d "$TMP/private-probe.XXXXXX")"
	dormant_source="$(sed -n '/^make_dormant_binary_non_executable() {$/,/^}$/p' "$UPGRADE_HUB")"
	stage_source="$(sed -n '/^stage_executable_probe() {$/,/^}$/p' "$UPGRADE_HUB")"
	cleanup_source="$(sed -n '/^cleanup_staged_binary_probes() {$/,/^}$/p' "$UPGRADE_HUB")"
	(
		BIN="$fixture/clawctl-hub"
		local source="$fixture/clawctl-hub.prev" PROBE='' got mode
		printf '#!/usr/bin/env bash\nprintf "probe-ok\\n"\n' >"$source"
		chmod 0755 "$source"
		STAGED_BINARY_PROBE_FDS=()
		eval "$cleanup_source"
		eval "$dormant_source"
		eval "$stage_source"
		stage_executable_probe "$source" PROBE
		mode="$(stat -c '%a' -- "$source")"
		[[ "$mode" == 600 ]]
		shopt -s nullglob
		local leftovers=("$fixture"/clawctl-hub.probe.*)
		shopt -u nullglob
		[[ ${#leftovers[@]} -eq 0 ]]
		got="$("$PROBE")"
		[[ "$got" == probe-ok ]]
		cleanup_staged_binary_probes
		if "$PROBE" >/dev/null 2>&1; then
			return 1
		fi
	)
}

# Execute the exact grant-preflight function with only systemd-run replaced by
# a deterministic command double. /usr/bin/timeout remains real, so non-zero
# child exits still exercise the set -e-sensitive capture path used in rollout.
operator_auth_preflight_fixture() {
	local mode=$1 source fake_dir fake_run args_file result
	fake_dir="$TMP/operator-auth-preflight"
	fake_run="$fake_dir/systemd-run"
	args_file="$fake_dir/args-$mode"
	mkdir -p "$fake_dir"
	printf '%s\n' \
		'#!/usr/bin/env bash' \
		'printf "%s\n" "$@" >"$FAKE_PREFLIGHT_ARGS"' \
		'case "$FAKE_PREFLIGHT_MODE" in' \
		'  success) printf "%s\n" "operator-auth-ready:v1 source=100.64.200.2 destination=100.64.200.2 authority=100.64.200.2:8787 capabilities=view,operate,admin self-only=true" ;;' \
		'  deny) printf "%s\n" "OPERATOR_CAPABILITY_REQUIRED" >&2; exit 42 ;;' \
		'  empty) exit 0 ;;' \
		'  wrong-version) printf "%s\n" "operator-auth-ready:v2 source=100.64.200.2 destination=100.64.200.2 authority=100.64.200.2:8787 capabilities=view,operate,admin self-only=true" ;;' \
		'  different-source) printf "%s\n" "operator-auth-ready:v1 source=100.100.10.20 destination=100.64.200.2 authority=100.64.200.2:8787 capabilities=view,operate,admin self-only=true" ;;' \
		'  multiline) printf "%s\n%s\n" "operator-auth-ready:v1 source=100.64.200.2 destination=100.64.200.2 authority=100.64.200.2:8787 capabilities=view,operate,admin self-only=true" "extra" ;;' \
		'  hang) sleep 5 ;;' \
		'  *) exit 99 ;;' \
		'esac' >"$fake_run"
	chmod +x "$fake_run"
	source="$(sed -n '/^run_operator_auth_preflight() {$/,/^}$/p' "$UPGRADE_HUB")"
	source="${source//\/usr\/bin\/systemd-run/$fake_run}"
	if [[ "$mode" == hang ]]; then
		source="${source/--kill-after=2s 15s/--kill-after=0.1s 0.2s}"
	fi
	(
		HUB_ENV="$TMP/hub env must stay opaque"
		LISTEN=''
		URL=''
		export FAKE_PREFLIGHT_MODE="$mode" FAKE_PREFLIGHT_ARGS="$args_file"
		eval "$source"
		if run_operator_auth_preflight /candidate/clawctl-hub.new; then
			result=0
		else
			result=$?
		fi
		printf '\nresolved-listen=%s resolved-url=%s\n' "$LISTEN" "$URL"
		exit "$result"
	)
}

systemd_unit_contract_fixture() {
	local mode=$1 source fixture
	source="$(sed -n '/^verify_systemd_unit_contract() {$/,/^}$/p' "$UPGRADE_HUB")"
	source="${source/\/usr\/bin\/timeout --kill-after=2s 10s \/usr\/bin\/systemctl/systemctl}"
	fixture="$TMP/systemd-contract-$mode"
	rm -rf "$fixture"
	mkdir -p "$fixture/home/.config/systemd/user" "$fixture/home/.config/clawctl" "$fixture/home/.local/bin"
	cp "$ROOT/ops/clawctl-hub.service" "$fixture/home/.config/systemd/user/clawctl-hub.service"
	if [[ "$mode" == disk-drift ]]; then
		printf '\n# unexplained local edit\n' >>"$fixture/home/.config/systemd/user/clawctl-hub.service"
	fi
	(
		HOME="$fixture/home"
		HUB_ENV="$fixture/home/.config/clawctl/hub.env"
		BIN="$fixture/home/.local/bin/clawctl-hub"
		DB="$fixture/home/.local/share/clawctl/clawctl.sqlite"
		UNIT=clawctl-hub.service
		FAKE_CONTRACT_MODE=$mode
		systemctl() {
			[[ "$FAKE_CONTRACT_MODE" != read-fail ]] || return 73
			local load_state=loaded fragment="$HOME/.config/systemd/user/clawctl-hub.service"
			local dropins='' need_reload=no envfiles="$HUB_ENV (ignore_errors=yes)"
			local environment='CLAWCTL_LISTEN=127.0.0.1:8787 CLAWCTL_OPERATOR_CAPABILITY_PREFIX= CLAWCTL_PUBLIC_URL= CLAWCTL_REPORT_AT=08:00'
			local unset_environment='' pam_name=''
			local exec_start="{ path=$BIN ; argv[]=$BIN --db $DB --listen \${CLAWCTL_LISTEN} --report-at \${CLAWCTL_REPORT_AT} --report-stamp \${CLAWCTL_REPORT_STAMP} ; ignore_errors=no ; }"
			case "$FAKE_CONTRACT_MODE" in
				not-loaded) load_state=not-found ;;
				wrong-fragment) fragment=/tmp/foreign.service ;;
				dropin) dropins=/tmp/override.conf ;;
				wrong-envfile) envfiles=/tmp/foreign.env ;;
				missing-default) environment='CLAWCTL_LISTEN=127.0.0.1:8787 CLAWCTL_OPERATOR_CAPABILITY_PREFIX=' ;;
				unset) unset_environment=CLAWCTL_PUBLIC_URL ;;
				pam) pam_name=login ;;
				wrong-exec) exec_start='{ path=/tmp/foreign ; argv[]=/tmp/foreign ; }' ;;
				wrong-db) exec_start="{ path=$BIN ; argv[]=$BIN --db /tmp/foreign.sqlite --listen \${CLAWCTL_LISTEN} --report-at \${CLAWCTL_REPORT_AT} --report-stamp \${CLAWCTL_REPORT_STAMP} ; ignore_errors=no ; }" ;;
				need-reload) need_reload=yes ;;
			esac
			printf 'LoadState=%s\nFragmentPath=%s\nDropInPaths=%s\nNeedDaemonReload=%s\nExecStart=%s\nEnvironment=%s\nEnvironmentFiles=%s\nUnsetEnvironment=%s\nPAMName=%s\n' \
				"$load_state" "$fragment" "$dropins" "$need_reload" "$exec_start" "$environment" "$envfiles" "$unset_environment" "$pam_name"
		}
		eval "$source"
		verify_systemd_unit_contract
	)
}

safe_upgrade_lock_fixture() {
	local mode=$1 fixture parent lock victim expected lock_rc=0
	fixture="$TMP/safe-lock-$mode"
	rm -rf "$fixture"
	mkdir -p "$fixture/parent"
	chmod 0700 "$fixture/parent"
	parent="$fixture/parent"
	lock="$parent/upgrade.lock"
	victim="$fixture/victim"
	expected="$fixture/expected"
	printf 'do-not-truncate-or-chmod\n' >"$victim"
	cp "$victim" "$expected"
	chmod 0640 "$victim"

	case "$mode" in
		symlink)
			ln -s "$victim" "$lock"
			;;
		hardlink)
			ln "$victim" "$lock"
			;;
		existing)
			cp "$victim" "$lock"
			chmod 0644 "$lock"
			;;
		parent-symlink)
			mkdir "$fixture/real-parent"
			chmod 0700 "$fixture/real-parent"
			ln -s "$fixture/real-parent" "$fixture/alias-parent"
			parent="$fixture/alias-parent"
			lock="$parent/upgrade.lock"
			;;
		group-writable-parent)
			chmod 0775 "$parent"
			;;
		group-readable-parent)
			chmod 0755 "$parent"
			;;
		*) return 99 ;;
	esac

	source "$SAFE_UPGRADE_LOCK"
	acquire_upgrade_lock "$lock" || lock_rc=$?
	if [[ $lock_rc -eq 0 ]]; then
		exec {UPGRADE_LOCK_FD}>&-
	fi
	case "$mode" in
		symlink|hardlink)
		[[ $lock_rc -eq 1 && "$(stat -c %a "$victim")" == 640 ]] && cmp -s -- "$victim" "$expected" || return 99
		return 1
		;;
		parent-symlink)
		[[ $lock_rc -eq 1 && ! -e "$fixture/real-parent/upgrade.lock" ]] || return 99
		return 1
		;;
		existing)
		[[ $lock_rc -eq 0 && "$(stat -c %a "$lock")" == 600 ]] && cmp -s -- "$lock" "$expected"
		;;
		group-writable-parent|group-readable-parent)
			[[ $lock_rc -eq 0 && "$(stat -c %a "$parent")" == 700 && -f "$lock" ]]
			;;
	esac
}

writer_lock_contention_fixture() {
	local fixture lock ready release holder lock_rc=0
	fixture="$TMP/writer-lock-contention"
	rm -rf "$fixture"
	mkdir -p "$fixture"
	chmod 0700 "$fixture"
	lock="$fixture/clawctl.sqlite.writer.lock"
	ready="$fixture/ready"
	release="$fixture/release"
	(
		exec 8<>"$lock"
		flock 8
		: >"$ready"
		while [[ ! -e "$release" ]]; do sleep 0.01; done
	) &
	holder=$!
	for _ in $(seq 1 100); do
		[[ -e "$ready" ]] && break
		sleep 0.01
	done
	source "$SAFE_UPGRADE_LOCK"
	acquire_writer_lock "$lock" || lock_rc=$?
	: >"$release"
	wait "$holder"
	[[ $lock_rc -eq 75 && -z "${WRITER_LOCK_FD:-}" ]]
}

stage_checked_in_unit_fixture() {
	local mode=$1 fixture source fake_systemctl
	fixture="$TMP/stage-function-$mode"
	rm -rf "$fixture"
	mkdir -p "$fixture"
	printf 'desired unit\n' >"$fixture/committed"
	cp "$fixture/committed" "$fixture/desired"
	printf 'old unit\n' >"$fixture/unit"
	fake_systemctl="$fixture/systemctl"
	printf '%s\n' \
		'#!/usr/bin/env bash' \
		'printf "%s\n" "$*" >>"$FAKE_STAGE_SYSTEMCTL_LOG"' \
		'[[ "$*" == "--user daemon-reload" ]] || exit 97' \
		'[[ "$FAKE_STAGE_SYSTEMCTL_MODE" != fail ]] || exit 73' >"$fake_systemctl"
	chmod +x "$fake_systemctl"
	source="$(sed -n '/^stage_checked_in_unit() {$/,/^}$/p' "$STAGE_HUB_UNIT")"
	source="${source//\/usr\/bin\/systemctl/$fake_systemctl}"
	(
		UNIT="$fixture/unit"
		DESIRED="$fixture/desired"
		before_pid=4321
		before_restarts=0
		before_invocation=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
		DESIRED_BLOB=fake-content-addressed-blob
		export FAKE_STAGE_SYSTEMCTL_LOG="$fixture/systemctl.log"
		FAKE_STAGE_SYSTEMCTL_MODE=success
		FAKE_STAGE_CONTRACT_MODE=stable
		export FAKE_STAGE_SYSTEMCTL_MODE FAKE_STAGE_CONTRACT_MODE
		read_loaded_contract() {
			local invocation=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa restarts=0 pid=4321
			case "$FAKE_STAGE_CONTRACT_MODE" in
				invocation-drift) invocation=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb ;;
				restart-invalid) restarts=not-a-number ;;
				pid-drift) pid=9876 ;;
			esac
			declare -gA LOADED=(
				[LoadState]=loaded
				[FragmentPath]="$UNIT"
				[DropInPaths]=''
				[NeedDaemonReload]=no
				[ActiveState]=active
				[MainPID]="$pid"
				[NRestarts]="$restarts"
				[InvocationID]="$invocation"
			)
		}
		git() {
			if [[ "$1" == cat-file && "$2" == blob && "$3" == "$DESIRED_BLOB" ]]; then
				command cat "$fixture/committed"
				return 0
			fi
			return 97
		}
		desired_blob_equals_file() {
			git cat-file blob "$DESIRED_BLOB" 2>/dev/null | cmp -s -- "$1" -
		}
		eval "$source"
		case "$mode" in
			success)
			stage_checked_in_unit
			;;
			worktree-drift)
			printf 'uncommitted bytes introduced after verification\n' >"$DESIRED"
			stage_checked_in_unit
			;;
			reload-fail)
			FAKE_STAGE_SYSTEMCTL_MODE=fail
			export FAKE_STAGE_SYSTEMCTL_MODE
			stage_checked_in_unit
			;;
			fail-rerun)
			FAKE_STAGE_SYSTEMCTL_MODE=fail
			export FAKE_STAGE_SYSTEMCTL_MODE
			local first_rc=0
			stage_checked_in_unit || first_rc=$?
			[[ $first_rc -eq 1 ]] || return 98
			cmp -s -- "$DESIRED" "$UNIT" || return 98
			FAKE_STAGE_SYSTEMCTL_MODE=success
			export FAKE_STAGE_SYSTEMCTL_MODE
			stage_checked_in_unit
			;;
			interrupt)
			mv() {
				command mv "$@"
				kill -TERM "$BASHPID"
			}
			stage_checked_in_unit
			;;
			invocation-drift|restart-invalid|pid-drift)
			FAKE_STAGE_CONTRACT_MODE="$mode"
			export FAKE_STAGE_CONTRACT_MODE
			stage_checked_in_unit
			;;
			*) return 99 ;;
		esac
	)
}

stage_repo_guard_fixture() {
	local mode=$1 fixture blob_source desired_source managed_source
	fixture="$TMP/stage-repo-$mode"
	rm -rf "$fixture"
	mkdir -p "$fixture/repo/ops"
	(
		cd "$fixture/repo" || exit 99
		git init -q
		printf 'old managed unit\n' >ops/clawctl-hub.service
		git add ops/clawctl-hub.service
		git -c user.name=Test -c user.email=test@example.invalid commit -qm old
		DESIRED="$fixture/repo/ops/clawctl-hub.service"
		UNIT="$fixture/installed.service"
		DESIRED_BLOB="$(git rev-parse --verify HEAD:ops/clawctl-hub.service)"
		blob_source="$(sed -n '/^desired_blob_equals_file() {$/,/^}$/p' "$STAGE_HUB_UNIT")"
		desired_source="$(sed -n '/^desired_unit_matches_head() {$/,/^}$/p' "$STAGE_HUB_UNIT")"
		managed_source="$(sed -n '/^installed_unit_is_managed() {$/,/^}$/p' "$STAGE_HUB_UNIT")"
		eval "$blob_source"
		eval "$desired_source"
		eval "$managed_source"
		case "$mode" in
			dirty-assume-unchanged)
			printf 'hidden dirty unit\n' >"$DESIRED"
			git update-index --assume-unchanged ops/clawctl-hub.service
			desired_unit_matches_head
			;;
			dirty-skip-worktree)
			printf 'hidden dirty unit\n' >"$DESIRED"
			git update-index --skip-worktree ops/clawctl-hub.service
			desired_unit_matches_head
			;;
			managed-history)
			cp "$DESIRED" "$UNIT"
			printf 'new managed unit\n' >"$DESIRED"
			git add ops/clawctl-hub.service
			git -c user.name=Test -c user.email=test@example.invalid commit -qm new
			DESIRED_BLOB="$(git rev-parse --verify HEAD:ops/clawctl-hub.service)"
			installed_unit_is_managed
			;;
			unmanaged)
			printf 'foreign customization\n' >"$UNIT"
			installed_unit_is_managed
			;;
			*) return 99 ;;
		esac
	)
}

file_absent() {
	[[ ! -e "$1" ]]
}

operator_auth_failure_handoff_fixture() {
	local fixture source
	fixture="$TMP/operator-auth-handoff"
	rm -rf "$fixture"
	mkdir -p "$fixture"
	printf 'candidate\n' >"$fixture/clawctl-hub.new"
	source="$(sed -n '/^echo "→ Preflight Tailscale operator grant/,/^stop_hub_for_database_move || exit 1$/p' "$UPGRADE_HUB")"
	(
		set -euo pipefail
		BIN="$fixture/clawctl-hub"
		run_operator_auth_preflight() { return 42; }
		stop_hub_for_database_move() { : >"$fixture/stop-called"; }
		eval "$source"
	)
}

operator_config_resolution_fixture() {
	local script=$1 mode=$2 source fixture
	fixture="$TMP/operator-config-resolution-$(basename "$script")-$mode"
	rm -rf "$fixture"
	mkdir -p "$fixture/home" "$fixture/xdg" "$fixture/real-xdg"
	chmod 0700 "$fixture/home" "$fixture/xdg" "$fixture/real-xdg"
	source="$(sed -n '/^resolve_operator_config_paths() {$/,/^}$/p' "$script")"
	(
		HOME="$fixture/home"
		OPERATOR_CONFIG_HOME=''
		OPERATOR_CONFIG_DIR=''
		OPERATOR_CONFIG=''
		case "$mode" in
			default) unset XDG_CONFIG_HOME ;;
			custom) XDG_CONFIG_HOME="$fixture/xdg" ;;
			relative) XDG_CONFIG_HOME='relative/config' ;;
			noncanonical) XDG_CONFIG_HOME="$fixture/xdg/../xdg" ;;
			symlink-root)
				rm -rf "$fixture/xdg"
				ln -s "$fixture/real-xdg" "$fixture/xdg"
				XDG_CONFIG_HOME="$fixture/xdg"
				;;
			*) return 99 ;;
		esac
		eval "$source"
		resolve_operator_config_paths || exit $?
		printf 'root=%s\ndir=%s\nfile=%s\n' \
			"$OPERATOR_CONFIG_HOME" "$OPERATOR_CONFIG_DIR" "$OPERATOR_CONFIG"
	)
}

operator_config_directory_fixture() {
	local script=$1 mode=$2 source fixture guard_rc=0
	fixture="$TMP/operator-config-directory-$(basename "$script")-$mode"
	rm -rf "$fixture"
	mkdir -p "$fixture"
	chmod 0700 "$fixture"
	if [[ "$script" == "$INSTALL_HUB" ]]; then
		source="$(sed -n '/^reject_unsafe_existing_directory() {$/,/^}$/p' "$script")
$(sed -n '/^ensure_owned_canonical_directory() {$/,/^}$/p' "$script")
$(sed -n '/^ensure_private_owned_directory() {$/,/^}$/p' "$script")
$(sed -n '/^ensure_operator_config_directory() {$/,/^}$/p' "$script")"
	else
		source="$(sed -n '/^ensure_operator_config_directory() {$/,/^}$/p' "$script")"
	fi
	OPERATOR_CONFIG_HOME="$fixture/xdg"
	OPERATOR_CONFIG_DIR="$OPERATOR_CONFIG_HOME/clawctl"
	case "$mode" in
		create) ;;
		symlink-final)
			mkdir "$OPERATOR_CONFIG_HOME" "$fixture/victim"
			chmod 0700 "$OPERATOR_CONFIG_HOME"
			chmod 0750 "$fixture/victim"
			ln -s "$fixture/victim" "$OPERATOR_CONFIG_DIR"
			;;
		writable-root)
			mkdir "$OPERATOR_CONFIG_HOME"
			chmod 0770 "$OPERATOR_CONFIG_HOME"
			;;
		*) return 99 ;;
	esac
	eval "$source"
	ensure_operator_config_directory || guard_rc=$?
	case "$mode" in
		create)
			[[ $guard_rc -eq 0 && ! -L "$OPERATOR_CONFIG_HOME" && ! -L "$OPERATOR_CONFIG_DIR" &&
				"$(stat -c '%a' "$OPERATOR_CONFIG_HOME")" == 700 &&
				"$(stat -c '%a' "$OPERATOR_CONFIG_DIR")" == 700 ]] || return 99
			;;
		symlink-final)
			[[ $guard_rc -eq 1 && -L "$OPERATOR_CONFIG_DIR" &&
				"$(stat -c '%a' "$fixture/victim")" == 750 ]] || return 99
			;;
		writable-root)
			[[ $guard_rc -eq 1 && "$(stat -c '%a' "$OPERATOR_CONFIG_HOME")" == 770 &&
				! -e "$OPERATOR_CONFIG_DIR" ]] || return 99
			;;
	esac
	return "$guard_rc"
}

install_private_directory_fixture() {
	local mode=$1 source fixture path guard_rc=0
	fixture="$TMP/install-private-directory-$mode"
	rm -rf "$fixture"
	mkdir -p "$fixture/parent"
	chmod 0700 "$fixture/parent"
	path="$fixture/parent/clawctl"
	source="$(sed -n '/^reject_unsafe_existing_directory() {$/,/^}$/p' "$INSTALL_HUB")
$(sed -n '/^ensure_private_owned_directory() {$/,/^}$/p' "$INSTALL_HUB")"
	case "$mode" in
		symlink)
			mkdir "$fixture/victim"
			chmod 0750 "$fixture/victim"
			ln -s "$fixture/victim" "$path"
			;;
		file)
			printf 'do-not-change\n' >"$path"
			chmod 0640 "$path"
			;;
		owned-directory)
			mkdir "$path"
			chmod 0755 "$path"
			;;
		*) return 99 ;;
	esac
	eval "$source"
	ensure_private_owned_directory "$path" 'test directory' || guard_rc=$?
	case "$mode" in
		symlink)
			[[ $guard_rc -eq 1 && -L "$path" && "$(stat -c '%a' "$fixture/victim")" == 750 ]] || return 99
			;;
		file)
			[[ $guard_rc -eq 1 && "$(stat -c '%a' "$path")" == 640 && "$(<"$path")" == do-not-change ]] || return 99
			;;
		owned-directory)
			[[ $guard_rc -eq 0 && -d "$path" && ! -L "$path" && "$(stat -c '%a' "$path")" == 700 ]] || return 99
			;;
	esac
	return "$guard_rc"
}

install_ancestor_symlink_fixture() {
	local ancestor=$1 source fixture path victim guard_rc=0
	fixture="$TMP/install-ancestor-symlink-$ancestor"
	rm -rf "$fixture"
	mkdir -p "$fixture/home" "$fixture/victim"
	chmod 0700 "$fixture/home"
	chmod 0750 "$fixture/victim"
	path="$fixture/home/.$ancestor"
	ln -s "$fixture/victim" "$path"
	source="$(sed -n '/^reject_unsafe_existing_directory() {$/,/^}$/p' "$INSTALL_HUB")"
	eval "$source"
	reject_unsafe_existing_directory "$path" 'install ancestor' || guard_rc=$?
	[[ $guard_rc -eq 1 && -L "$path" && "$(stat -c '%a' "$fixture/victim")" == 750 ]] || return 99
	case "$ancestor" in
		config) [[ ! -e "$fixture/victim/systemd" && ! -e "$fixture/victim/clawctl" ]] || return 99 ;;
		local) [[ ! -e "$fixture/victim/bin" && ! -e "$fixture/victim/share" ]] || return 99 ;;
		*) return 99 ;;
	esac
	return "$guard_rc"
}

agent_installer_complete_fixture() (
	local fixture="$TMP/agent-installer-complete-${1:-account}" mock home token tailscale_key log install_agent system_unit_dir
	local install_flags=()
	unset HTTPS_PROXY https_proxy HTTP_PROXY http_proxy NO_PROXY no_proxy
	export CLAWCTL_ETC_ENVIRONMENT="$TMP/agent-installer-environment"
	: >"$CLAWCTL_ETC_ENVIRONMENT"
	mock="$fixture/mock"
	home="$fixture/home"
	token="$fixture/explicit-token"
	tailscale_key="$fixture/tailscale-key"
	log="$fixture/calls"
	system_unit_dir="$fixture/systemd/system"
	rm -rf "$fixture"
	mkdir -p "$mock" "$home"
	chmod 0700 "$home"
	printf '%s\n' 'one-time-token' >"$token"
	printf '%s\n' 'tskey-auth-test' >"$tailscale_key"
	chmod 0600 "$token" "$tailscale_key"

	printf '%s\n' '#!/usr/bin/env bash' \
		'printf "sudo %s\n" "$*" >>"$AGENT_TEST_LOG"' \
		'if [[ "$1" == "-n" && "$2" == true ]]; then exit "${FAIL_SUDO_NONINTERACTIVE:-0}"; fi' \
		'if [[ "$1" == "-v" ]]; then exit 0; fi' \
		'if [[ "$1" == install ]]; then shift; args=(); while [[ $# -gt 0 ]]; do case "$1" in -o|-g) shift 2 ;; *) args+=("$1"); shift ;; esac; done; exec install "${args[@]}"; fi'  \
		'if [[ "$1" == "env" && "$2" == TARGET_USER=* ]]; then exit 0; fi' \
		'exec "$@"' >"$mock/sudo"
	printf '%s\n' '#!/usr/bin/env bash' \
		'printf "systemctl %s\n" "$*" >>"$AGENT_TEST_LOG"' \
		'if [[ "$*" == "--user start clawctl-agent.service" && "${FAIL_ROLLBACK_START:-0}" == 1 ]]; then exit 1; fi' \
		'if [[ "$*" == "restart clawctl-agent.service" && "${FAIL_START:-0}" == 1 ]]; then exit 1; fi' \
		'case "$*" in' \
		'  *property=NRestarts*) echo "${TEST_RESTARTS:-0}" ;;' \
		'  *property=MainPID*) echo 4242 ;;' \
		'  *property=LoadState*) echo loaded ;;' \
		'  *property=FragmentPath*) echo "$AGENT_TEST_SYSTEM_UNIT/clawctl-agent.service" ;;' \
		'  *property=User*) echo "$AGENT_TEST_USER" ;;' \
		'  *property=ProtectSystem*) echo strict ;;' \
		'  *property=ProtectHome*) echo read-only ;;' \
		'esac' \
		'exit 0' >"$mock/systemctl"
	printf '%s\n' '#!/usr/bin/env bash' \
		'if [[ "$1" == "show-user" ]]; then echo yes; fi' \
		'exit 0' >"$mock/loginctl"
	printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"$mock/busctl"
	printf '%s\n' '#!/usr/bin/env bash' \
		'if [[ "$1" == "ip" && "$2" == "-4" ]]; then' \
		'  [[ -f "$TAILSCALE_TEST_STATE" ]] || exit 1' \
		'  echo 100.64.0.77' \
		'elif [[ "$1" == "up" && "$2" == --auth-key=file:* ]]; then' \
		'  key_file=${2#--auth-key=file:}' \
		'  [[ "$(<"$key_file")" == tskey-auth-test ]] || exit 3' \
		'  echo tailscale-up >>"$TAILSCALE_TEST_LOG"' \
		'  touch "$TAILSCALE_TEST_STATE"' \
		'else' \
		'  exit 2' \
		'fi' >"$mock/tailscale"
	printf '%s\n' '#!/usr/bin/env bash' \
		'if [[ "$1" == "-o" && "$2" == "uid=" ]]; then echo "$AGENT_TEST_UID"; else echo clawctl-agent; fi' >"$mock/ps"
	printf '%s\n' '#!/usr/bin/env bash' 'echo podman-readiness >>"$AGENT_TEST_LOG"; echo true' >"$mock/systemd-run"
	printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"$mock/podman"
	printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"$mock/newuidmap"
	printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"$mock/newgidmap"
	printf '%s\n' '#!/usr/bin/env bash' \
		'printf "%s\\n" "$*" >>"$AGENT_TEST_LOG"' \
		'case "$1" in' \
		'  version) echo test-version ;;' \
		'  enroll) ' \
		'    for ((i=1;i<=$#;i++)); do if [[ "${!i}" == "--token-file" ]]; then j=$((i+1)); [[ "$(cat -- "${!j}")" == "${EXPECTED_ENROLL_TOKEN:-one-time-token}" ]] || exit 4; fi; done ' \
		'    if [[ "${FAIL_ENROLL:-0}" == "1" ]]; then [[ -z "${CLAWCTL_CONFIG:-}" ]] || { printf "partial\n" >"$CLAWCTL_CONFIG"; chmod 0600 "$CLAWCTL_CONFIG"; }; exit 1; fi ' \
		'    hub=""; for ((i=1;i<=$#;i++)); do if [[ "${!i}" == "--hub" ]]; then j=$((i+1)); hub="${!j}"; break; fi; done ' \
		'    config=${CLAWCTL_CONFIG:-$HOME/.config/clawctl/agent.json}; mkdir -p "$(dirname "$config")"; printf "{\"hub_url\":\"%s\"}\\n" "$hub" >"$config"; chmod 0600 "$config" ;;' \
		'  verify) ' \
		'    if [[ "${FAIL_VERIFY:-}" == "1" ]]; then exit 1; fi ' \
		'    echo "Hub ready: machine_id=test checkin=2026-09-10T18:00:00Z jobs=enabled agent=test-version" ;;' \
		'  *) exit 1 ;;' \
		'esac' >"$fixture/clawctl-agent"
	chmod 0755 "$mock/sudo" "$mock/systemctl" "$mock/loginctl" "$mock/busctl" "$mock/tailscale" "$mock/ps" \
		"$mock/systemd-run" "$mock/podman" "$mock/newuidmap" "$mock/newgidmap" \
		"$fixture/clawctl-agent"
	printf '%s\n' '#!/usr/bin/env bash' '[[ "${TEST_SELINUX:-0}" == 1 ]]' >"$mock/selinuxenabled"
	printf '%s\n' '#!/usr/bin/env bash' 'echo "restorecon $*" >>"$AGENT_TEST_LOG"' >"$mock/restorecon"
	chmod 0755 "$mock/selinuxenabled" "$mock/restorecon"
	mkdir -p "$home/.local/bin"
	printf 'legacy-binary\n' >"$home/.local/bin/clawctl-agent"
	cp "$AGENT_UNIT" "$fixture/clawctl-agent.service"
	cp "$ROOT/ops/clawctl-hermes.service" "$fixture/clawctl-hermes.service"
	cp "$ROOT/ops/openclaw-gateway.service" "$fixture/openclaw-gateway.service"
	install_agent="$fixture/install-agent.sh"
	sed -e "s#/usr/bin/podman#$mock/podman#g" -e "s#/sys/fs/selinux/enforce#$fixture/selinux-enforce#g" "$INSTALL_AGENT" >"$install_agent"
	chmod 0755 "$install_agent"
	# The fixture account's passwd home is the fixture home in both modes.
	printf '#!/usr/bin/env bash\nprintf "fixture:x:%%s:%%s::%%s:/bin/bash\\n" "$(id -u)" "$(id -g)" "$AGENT_TEST_HOME"\n' >"$mock/getent"
	chmod 0755 "$mock/getent"
	export AGENT_TEST_HOME="$home"
	if [[ ${1:-} == root ]]; then
		# Exercise root dispatch without requiring root or touching a host account.
		printf '%s\n' '#!/usr/bin/env bash' 'exit 93' >"$mock/sudo"
		printf '%s\n' '#!/usr/bin/env bash' \
			'[[ $1 == -u && $2 == "$AGENT_TEST_USER" && $3 == -- ]] || exit 94' \
			'printf "runuser %s\n" "$*" >>"$AGENT_TEST_LOG"' \
			'shift 3; exec "$@"' >"$mock/runuser"
		chmod 0755 "$mock/runuser"
		sed -i 's/\[\[ $EUID == 0 \&\&/[[ 0 == 0 \&\&/' "$install_agent"
		printf '%s\n' '#!/usr/bin/env bash' 'args=(); while (($#)); do case "$1" in -o|-g) shift 2 ;; *) args+=("$1"); shift ;; esac; done; exec /usr/bin/install "${args[@]}"' >"$mock/install"
		printf '%s\n' '#!/usr/bin/env bash' 'if [[ ${1:-} == TARGET_USER=* ]]; then exit 0; fi; exec /usr/bin/env "$@"' >"$mock/env"
		chmod 0755 "$mock/install" "$mock/env"
		install_flags=(--user "$(id -un)")
	fi

	HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" TAILSCALE_TEST_LOG="$log" \
		TAILSCALE_TEST_STATE="$fixture/tailscale-state" PATH="$mock:$PATH" \
		CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$system_unit_dir" AGENT_TEST_SYSTEM_UNIT="$system_unit_dir" \
		AGENT_TEST_USER="$(id -un)" AGENT_TEST_UID="$EUID" \
		"$install_agent" "${install_flags[@]}" --hub http://100.64.0.1:8787 --token-file "$token" \
		--tailscale-auth-key-file "$tailscale_key" --binary "$fixture/clawctl-agent" || return
	[[ -f "$system_unit_dir/clawctl-agent.service" ]] || return 91
	grep -Fxq "ExecStart=$fixture/system-bin/clawctl-agent" "$system_unit_dir/clawctl-agent.service" || return 91
	if [[ ${1:-} != root ]]; then grep -Fxq 'sudo -n true' "$log" || return 91; fi
	! grep -q restorecon "$log" || return 91
	[[ "$(cat "$home/.local/bin/clawctl-agent")" == legacy-binary ]] || return 91
	[[ ! -e "$home/.config/systemd/user/clawctl-agent.service" ]] || return 98
	grep -Fq "User=$(id -un)" "$system_unit_dir/clawctl-agent.service" || return 99
	! grep -Fq 'CLAWCTL_AGENT_' "$system_unit_dir/clawctl-agent.service" || return 100
	# The rendered unit names the agent's home once, by its resolved path.
	grep -Fxq "ReadWritePaths=$(readlink -f "$home")" "$system_unit_dir/clawctl-agent.service" || return 89
	[[ -f "$home/.config/systemd/user/clawctl-hermes.service" ]] || return 96
	[[ -f "$home/.config/systemd/user/openclaw-gateway.service" ]] || return 97
	[[ -x "$fixture/system-bin/clawctl-agent" ]] || return 92
	[[ -z $(find "$fixture" -name 'clawctl-policy-helper*' -print -quit) ]] || return 92
	[[ -d "$home/.local/share/clawctl/hermes/data" && -d "$home/.local/share/containers" ]] || return 97
	grep -Fq 'enroll --hub http://100.64.0.1:8787 --token-file' "$log" || return 93
	grep -Fq 'verify --hub http://100.64.0.1:8787 --since ' "$log" || return 94
	grep -Fxq 'tailscale-up' "$log" || return 95

	if [[ ${1:-} == root ]]; then
		grep -Fq "runuser -u $(id -un) -- " "$log" || return 96
		local delivered_token
		delivered_token=$(sed -n 's/^enroll .*--token-file //p' "$log" | head -1)
		[[ -n "$delivered_token" && ! -e "$delivered_token" ]] || return 97
		return 0
	fi

	# Re-enrollment Case 1: existing config same hub -> skip enroll
	rm -f "$log"
	HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" TAILSCALE_TEST_LOG="$log" \
		TAILSCALE_TEST_STATE="$fixture/tailscale-state" PATH="$mock:$PATH" \
		CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$system_unit_dir" AGENT_TEST_SYSTEM_UNIT="$system_unit_dir" \
		AGENT_TEST_USER="$(id -un)" AGENT_TEST_UID="$EUID" \
		"$install_agent" --hub http://100.64.0.1:8787 --binary "$fixture/clawctl-agent" || return 101
	grep -q 'enroll --hub' "$log" && return 102

	# Re-enrollment Case 2: existing config different hub without flag -> fails with hint
	rm -f "$log"
	if HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" TAILSCALE_TEST_LOG="$log" \
		TAILSCALE_TEST_STATE="$fixture/tailscale-state" PATH="$mock:$PATH" \
		CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$system_unit_dir" AGENT_TEST_SYSTEM_UNIT="$system_unit_dir" \
		AGENT_TEST_USER="$(id -un)" AGENT_TEST_UID="$EUID" \
		"$install_agent" --hub http://100.64.0.2:8787 --binary "$fixture/clawctl-agent" >"$fixture/out2" 2>&1; then
		return 103
	fi
	grep -q 'enrolled to a different Hub' "$fixture/out2" || return 104

	# Re-enrollment Case 3: --reenroll success
	rm -f "$system_unit_dir/clawctl-agent.service"
	printf 'legacy-unit\n' >"$home/.config/systemd/user/clawctl-agent.service"
	rm -f "$log"
	HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" TAILSCALE_TEST_LOG="$log" \
		TAILSCALE_TEST_STATE="$fixture/tailscale-state" PATH="$mock:$PATH" \
		CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$system_unit_dir" AGENT_TEST_SYSTEM_UNIT="$system_unit_dir" \
		AGENT_TEST_USER="$(id -un)" AGENT_TEST_UID="$EUID" \
		"$install_agent" --hub http://100.64.0.2:8787 --reenroll --token-file "$token" --binary "$fixture/clawctl-agent" || return 105
	appears_in_order3 'enroll --hub' 'systemctl --user stop clawctl-agent.service' 'verify --hub' "$log" || return 106
	appears_before 'verify --hub' 'systemctl --user disable --now' "$log" || return 106
	[[ ! -e "$home/.config/systemd/user/clawctl-agent.service" ]] || return 106
	local backups=("$home"/.config/clawctl/agent.json.pre-reenroll-*)
	[[ ${#backups[@]} -eq 1 ]] || return 107
	[[ "$(stat -c '%a' "${backups[0]}")" == "600" ]] || return 108
	grep -q '100.64.0.1' "${backups[0]}" || return 109
	grep -q '100.64.0.2' "$home/.config/clawctl/agent.json" || return 110

	# Re-enrollment Case 4: --reenroll with failing enroll stub -> original restored
	rm -f "$log"
	rm -f "$home"/.config/clawctl/agent.json.pre-reenroll-*
	cp "$home/.config/clawctl/agent.json" "$fixture/agent.before"
	if FAIL_ENROLL=1 HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" TAILSCALE_TEST_LOG="$log" \
		TAILSCALE_TEST_STATE="$fixture/tailscale-state" PATH="$mock:$PATH" \
		CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$system_unit_dir" AGENT_TEST_SYSTEM_UNIT="$system_unit_dir" \
		AGENT_TEST_USER="$(id -un)" AGENT_TEST_UID="$EUID" \
		"$install_agent" --hub http://100.64.0.3:8787 --reenroll --token-file "$token" --binary "$fixture/clawctl-agent" >"$fixture/out4" 2>&1; then
		return 111
	fi
	grep -qi 'left untouched' "$fixture/out4" || return 112
	! grep -q "systemctl .*stop" "$log" || return 123
	[[ ! -e "$home/.config/clawctl/agent.json.reenroll-new" ]] || return 123
	grep -q '100.64.0.2' "$home/.config/clawctl/agent.json" || return 113
	cmp -s "$home/.config/clawctl/agent.json" "$fixture/agent.before" || return 114
	local restored_backups=("$home"/.config/clawctl/agent.json.pre-reenroll-*)
	[[ ! -e "${restored_backups[0]}" ]] || return 115

	# Re-enrollment Case 5: --reenroll when existing config points at the SAME hub still re-enrolls
	rm -f "$log"
	rm -f "$home"/.config/clawctl/agent.json.pre-reenroll-*
	HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" TAILSCALE_TEST_LOG="$log" \
		TAILSCALE_TEST_STATE="$fixture/tailscale-state" PATH="$mock:$PATH" \
		CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$system_unit_dir" AGENT_TEST_SYSTEM_UNIT="$system_unit_dir" \
		AGENT_TEST_USER="$(id -un)" AGENT_TEST_UID="$EUID" \
		"$install_agent" --hub http://100.64.0.2:8787 --reenroll --token-file "$token" --binary "$fixture/clawctl-agent" || return 116
	grep -q 'systemctl stop clawctl-agent.service' "$log" || return 117
	grep -Fq 'enroll --hub http://100.64.0.2:8787 --token-file' "$log" || return 118
	local same_hub_backups=("$home"/.config/clawctl/agent.json.pre-reenroll-*)
	[[ ${#same_hub_backups[@]} -eq 1 ]] || return 119
	[[ "$(stat -c '%a' "${same_hub_backups[0]}")" == "600" ]] || return 120
	grep -q '100.64.0.2' "${same_hub_backups[0]}" || return 121
	grep -q '100.64.0.2' "$home/.config/clawctl/agent.json" || return 122

	# Re-enrollment Case 6: failed verify restores previous config and system unit
	rm -f "$log"
	rm -f "$home"/.config/clawctl/agent.json.pre-reenroll-*
	cp "$home/.config/clawctl/agent.json" "$fixture/agent.before"
	printf "# previous system unit\n" >>"$system_unit_dir/clawctl-agent.service"
	cp "$system_unit_dir/clawctl-agent.service" "$fixture/unit.before"
	if FAIL_VERIFY=1 HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" TAILSCALE_TEST_LOG="$log" \
		TAILSCALE_TEST_STATE="$fixture/tailscale-state" PATH="$mock:$PATH" \
		CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$system_unit_dir" AGENT_TEST_SYSTEM_UNIT="$system_unit_dir" \
		AGENT_TEST_USER="$(id -un)" AGENT_TEST_UID="$EUID" \
		"$install_agent" --hub http://100.64.0.3:8787 --reenroll --token-file "$token" --binary "$fixture/clawctl-agent" >"$fixture/out6" 2>&1; then
		return 124
	fi
	local verify_fail_backups=("$home"/.config/clawctl/agent.json.pre-reenroll-*)
	[[ ${#verify_fail_backups[@]} -eq 1 ]] || return 125
	[[ -f "${verify_fail_backups[0]}" ]] || return 126
	grep -Fq 'Rollback completed' "$fixture/out6" || return 127
	grep -Fq 'NEW Hub' "$fixture/out6" || return 127
	cmp -s "$fixture/agent.before" "$home/.config/clawctl/agent.json" || return 127
	cmp -s "$fixture/unit.before" "$system_unit_dir/clawctl-agent.service" || return 127
	local failed_configs=("$home"/.config/clawctl/agent.json.failed-reenroll-*)
	[[ "$(stat -c '%a' "${failed_configs[0]}")" == 600 ]] || return 127

	# Keyed package cases use the same full installer stubs and re-enroll path.
	keyed_fixture_run() {
		HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" TAILSCALE_TEST_LOG="$log" \
			TAILSCALE_TEST_STATE="$fixture/tailscale-state" PATH="$mock:$PATH" \
			CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$system_unit_dir" AGENT_TEST_SYSTEM_UNIT="$system_unit_dir" \
			AGENT_TEST_USER="$(id -un)" AGENT_TEST_UID="$EUID" \
			"$install_agent" "$@" >"$fixture/keyed-output" 2>&1
	}
	# Legacy-only rollback keeps the user unit and binary and removes the new system unit.
	rm -f "$system_unit_dir/clawctl-agent.service" "$log"
	printf 'legacy-unit\n' >"$home/.config/systemd/user/clawctl-agent.service"
	cp "$home/.config/clawctl/agent.json" "$fixture/legacy.before"
	if FAIL_VERIFY=1 keyed_fixture_run --reenroll --hub https://new.example.com --token-file "$token"; then return 160; fi
	cmp -s "$fixture/legacy.before" "$home/.config/clawctl/agent.json" || return 161
	[[ -f "$home/.config/systemd/user/clawctl-agent.service" && ! -e "$system_unit_dir/clawctl-agent.service" ]] || return 162
	grep -Fxq 'systemctl --user start clawctl-agent.service' "$log" || return 163
	grep -Fxq 'systemctl --user enable clawctl-agent.service' "$log" || return 164
	[[ "$(cat "$home/.local/bin/clawctl-agent")" == legacy-binary ]] || return 165

	# Both a top-level start failure (ERR trap) and a post-start gate (fail path) roll back.
	local failure_case
	for failure_case in start checks; do
		rm -f "$log"
		if [[ "$failure_case" == start ]]; then
			if FAIL_START=1 keyed_fixture_run --reenroll --hub https://new.example.com --token-file "$token"; then return 171; fi
		else
			if TEST_RESTARTS=1 keyed_fixture_run --reenroll --hub https://new.example.com --token-file "$token"; then return 172; fi
		fi
		grep -Fq 'Rollback completed' "$fixture/keyed-output" || return 173
		cmp -s "$fixture/legacy.before" "$home/.config/clawctl/agent.json" || return 174
		[[ -f "$home/.config/systemd/user/clawctl-agent.service" && ! -e "$system_unit_dir/clawctl-agent.service" ]] || return 175
		grep -Fxq 'systemctl --user start clawctl-agent.service' "$log" || return 176
	done

	# Failed recovery gives concrete manual commands without losing the config backup.
	if FAIL_VERIFY=1 FAIL_ROLLBACK_START=1 keyed_fixture_run --reenroll --hub https://new.example.com --token-file "$token"; then return 177; fi
	grep -Fq 'Rollback failed. Manual recovery steps:' "$fixture/keyed-output" || return 178
	grep -Fq 'install -m 0600' "$fixture/keyed-output" || return 179
	grep -Fq 'systemctl --user start clawctl-agent.service' "$fixture/keyed-output" || return 180

	# Noninteractive sudo fallback, SELinux restorecon, and optional podman setup.
	rm -f "$log"
	TEST_SELINUX=1 FAIL_SUDO_NONINTERACTIVE=1 keyed_fixture_run --hub http://100.64.0.2:8787 --no-tailscale --no-container-runtime || return 166
	appears_before 'sudo -n true' 'sudo -v' "$log" || return 167
	grep -Fxq "restorecon -F $fixture/system-bin/clawctl-agent" "$log" || return 168
	grep -Fq 'Container runtime: skipped (--no-container-runtime); Hermes container jobs need podman' "$fixture/keyed-output" || return 169
	! grep -E 'podman|TARGET_USER=' "$log" || return 170
	printf '%s\r\n' 'https://hub.example.com' >"$fixture/hub-url"
	printf '%s\n' 'one-time-token' >"$fixture/enroll-token"
	chmod 0644 "$fixture/enroll-token"
	if keyed_fixture_run --reenroll; then return 130; fi
	grep -Fq 'chmod 600 enroll-token' "$fixture/keyed-output" || return 131
	[[ -f "$fixture/enroll-token" ]] || return 132

	chmod 0600 "$fixture/enroll-token"
	rm -f "$log"
	keyed_fixture_run --reenroll || return 133
	grep -Fq "enroll --hub https://hub.example.com --token-file $fixture/enroll-token" "$log" || return 134
	grep -Fq 'Tailscale: skipped (Hub reached over HTTPS)' "$fixture/keyed-output" || return 135
	grep -Fq 'tailscale=skipped' "$fixture/keyed-output" || return 136
	grep -Fq 'Embedded enroll-token removed' "$fixture/keyed-output" || return 137
	[[ ! -e "$fixture/enroll-token" ]] || return 138
	! grep -q 'tailscale' "$log" || return 139
	! grep -q 'one-time-token' "$fixture/keyed-output" || return 140

	# Explicit Hub and token-file override even invalid/insecure embedded files.
	printf '%s\n' 'invalid-hub' >"$fixture/hub-url"
	printf '%s\n' 'unused-embedded-secret' >"$fixture/enroll-token"
	chmod 0644 "$fixture/enroll-token"
	rm -f "$log"
	keyed_fixture_run --reenroll --hub http://100.64.0.4:8787 --token-file "$token" --no-tailscale || return 141
	grep -Fq "enroll --hub http://100.64.0.4:8787 --token-file $token" "$log" || return 142
	grep -Fq 'Tailscale: skipped (--no-tailscale)' "$fixture/keyed-output" || return 143
	! grep -q 'tailscale' "$log" || return 144
	[[ -f "$fixture/enroll-token" ]] || return 145

	# Explicit --token also overrides the embedded file and never appears in output.
	rm -f "$log"
	EXPECTED_ENROLL_TOKEN=explicit-secret keyed_fixture_run --reenroll --hub https://override.example.com --token explicit-secret || return 146
	grep -Fq 'enroll --hub https://override.example.com --token-file' "$log" || return 147
	! grep -q 'explicit-secret' "$fixture/keyed-output" "$log" || return 148
	[[ -f "$fixture/enroll-token" ]] || return 149

	# Failed enrollment retains the embedded secret and restores the old config.
	printf '%s\n' 'https://hub.example.com' >"$fixture/hub-url"
	printf '%s\n' 'one-time-token' >"$fixture/enroll-token"
	chmod 0600 "$fixture/enroll-token"
	cp "$home/.config/clawctl/agent.json" "$fixture/keyed-before"
	if FAIL_ENROLL=1 keyed_fixture_run --reenroll; then return 150; fi
	[[ -f "$fixture/enroll-token" ]] || return 151
	cmp -s "$home/.config/clawctl/agent.json" "$fixture/keyed-before" || return 152

	# Fresh install consumes the embedded files without flags.
	rm -f "$home/.config/clawctl/agent.json" "$log"
	keyed_fixture_run || return 153
	[[ ! -e "$fixture/enroll-token" ]] || return 154
	grep -Fq 'enroll --hub https://hub.example.com --token-file' "$log" || return 155
	# A keyed package from a Hub on this machine enrolls at loopback without Tailscale.
	printf '%s\n' 'http://127.0.0.1:8787' >"$fixture/hub-url"
	printf '%s\n' 'one-time-token' >"$fixture/enroll-token"
	chmod 0600 "$fixture/enroll-token"
	rm -f "$log"
	keyed_fixture_run --reenroll || return 156
	grep -Fq "enroll --hub http://127.0.0.1:8787 --token-file $fixture/enroll-token" "$log" || return 157
	grep -Fq 'Tailscale: skipped (Hub on this machine)' "$fixture/keyed-output" || return 158
	grep -Fq 'tailscale=skipped' "$fixture/keyed-output" || return 159
	! grep -q 'tailscale' "$log" || return 159
	# Proxy cases reuse the full installer mocks, including fresh install and rollback.
	local dropin="$system_unit_dir/clawctl-agent.service.d/10-proxy.conf"
	proxy_fixture_run() {
		rm -f "$log"
		keyed_fixture_run --hub https://hub.example.com --token-file "$token" "$@"
	}
	[[ ! -e "$dropin" ]] || return 180
	cat >"$CLAWCTL_ETC_ENVIRONMENT" <<'EOF'
# Data, not shell code
export HTTPS_PROXY="http://proxy.example.com:8080"
HTTP_PROXY='http://proxy.example.com:3128'
no_proxy='hub.example.com,10.0.0.0/8'
IGNORED=$(touch should-not-execute)
EOF
	# Fresh install also writes the drop-in before loading/starting the unit.
	rm -f "$home/.config/clawctl/agent.json"
	proxy_fixture_run || return 181
	cat >"$fixture/proxy.expected" <<'EOF'
# Managed by clawctl install-agent.sh: proxy settings detected at install time.
[Service]
Environment="HTTPS_PROXY=http://proxy.example.com:8080"
Environment="https_proxy=http://proxy.example.com:8080"
Environment="HTTP_PROXY=http://proxy.example.com:3128"
Environment="http_proxy=http://proxy.example.com:3128"
Environment="NO_PROXY=hub.example.com,10.0.0.0/8"
Environment="no_proxy=hub.example.com,10.0.0.0/8"
EOF
	cmp -s "$fixture/proxy.expected" "$dropin" || return 182
	[[ "$(stat -c '%a' "$dropin")" == 644 ]] || return 183
	appears_before "sudo mv -f $dropin.new $dropin" 'sudo systemctl daemon-reload' "$log" || return 184
	appears_before "sudo mv -f $dropin.new $dropin" 'sudo systemctl restart clawctl-agent.service' "$log" || return 185
	HTTPS_PROXY=http://proxy.example.com:9090 proxy_fixture_run || return 186
	grep -Fxq 'Environment="HTTPS_PROXY=http://proxy.example.com:9090"' "$dropin" || return 187
	grep -Fxq 'Environment="https_proxy=http://proxy.example.com:9090"' "$dropin" || return 188
	# Explicit values in both cases remain distinct.
	HTTPS_PROXY=http://proxy.example.com:9090 https_proxy=http://proxy.example.com:9091 proxy_fixture_run || return 189
	grep -Fxq 'Environment="https_proxy=http://proxy.example.com:9091"' "$dropin" || return 190
	HTTPS_PROXY=http://user:fixture-password@proxy.example.com:8080 proxy_fixture_run || return 191
	[[ "$(stat -c '%a' "$dropin")" == 600 ]] || return 192
	! grep -Fq 'fixture-password' "$fixture/keyed-output" "$log" || return 193
	: >"$CLAWCTL_ETC_ENVIRONMENT"
	cp "$dropin" "$fixture/proxy.before"
	proxy_fixture_run || return 194
	cmp -s "$fixture/proxy.before" "$dropin" || return 195
	[[ "$(stat -c '%a' "$dropin")" == 600 ]] || return 195
	grep -Fq 'existing 10-proxy.conf left in place' "$fixture/keyed-output" || return 196
	rm -f "$dropin"
	proxy_fixture_run || return 197
	[[ ! -e "$dropin" ]] || return 198
	HTTPS_PROXY=http://proxy.example.com:8080 proxy_fixture_run --no-proxy-dropin || return 199
	[[ ! -e "$dropin" ]] || return 200
	# File and invoking-env injection attempts, specifiers, and control bytes.
	printf '%s\n' 'HTTPS_PROXY="http://proxy.example.com"' '[Service]' 'Environment="INJECTED=yes"' >"$CLAWCTL_ETC_ENVIRONMENT"
	printf 'HTTP_PROXY=http://proxy.example.com\000bad\nno_proxy=bad%%value\n' >>"$CLAWCTL_ETC_ENVIRONMENT"
	HTTPS_PROXY=$'http://proxy.example.com\n[Service]' proxy_fixture_run || return 201
	[[ ! -e "$dropin" ]] || return 202
	grep -Fq 'Warning: skipping unsafe proxy variable HTTPS_PROXY' "$fixture/keyed-output" || return 203
	grep -Fq 'Warning: skipping unsafe proxy variable HTTP_PROXY' "$fixture/keyed-output" || return 204
	grep -Fq 'Warning: skipping unsafe proxy variable no_proxy' "$fixture/keyed-output" || return 205
	printf '%s\n' 'HTTPS_PROXY="http://proxy.example.com' '[Service]' 'Environment="INJECTED=yes"' >"$CLAWCTL_ETC_ENVIRONMENT"
	proxy_fixture_run || return 206
	[[ ! -e "$dropin" ]] || return 207
	printf '%s\n' 'HTTPS_PROXY=http://proxy.example.com"bad' >"$CLAWCTL_ETC_ENVIRONMENT"
	proxy_fixture_run || return 207
	[[ ! -e "$dropin" ]] || return 207
	grep -Fq 'Warning: skipping unsafe proxy variable HTTPS_PROXY' "$fixture/keyed-output" || return 207
	printf '%s\n' 'HTTPS_PROXY=http://proxy.example.com:8080' >"$CLAWCTL_ETC_ENVIRONMENT"
	proxy_fixture_run || return 208
	# An empty invoking-env value does not override /etc/environment.
	HTTPS_PROXY= proxy_fixture_run || return 215
	grep -Fxq 'Environment="HTTPS_PROXY=http://proxy.example.com:8080"' "$dropin" || return 216
	cp "$dropin" "$fixture/proxy.before"
	if FAIL_VERIFY=1 keyed_fixture_run --reenroll --hub https://new.example.com --token-file "$token"; then return 209; fi
	grep -Fq 'Rollback completed' "$fixture/keyed-output" || return 210
	cmp -s "$fixture/proxy.before" "$dropin" || return 211
	# Rollback from a legacy-only installation removes the unit, preserving its drop-in.
	rm -f "$system_unit_dir/clawctl-agent.service"
	if FAIL_VERIFY=1 keyed_fixture_run --reenroll --hub https://new.example.com --token-file "$token"; then return 212; fi
	[[ ! -e "$system_unit_dir/clawctl-agent.service" ]] || return 213
	cmp -s "$fixture/proxy.before" "$dropin" || return 214
	unset -f proxy_fixture_run
	unset -f keyed_fixture_run

)

# With "keyed", the directory is laid out as a keyed package: hub-url and
# enroll-token beside the installer, which runs with no flags.
macos_agent_installer_complete_fixture() {
	local layout=${1:-generic} fixture mock home token log install_macos real_stat args
	fixture="$TMP/macos-agent-installer-$layout"
	mock="$fixture/mock"
	home="$fixture/home"
	token="$fixture/enroll-token"
	log="$fixture/calls"
	real_stat=$(command -v stat)
	mkdir -p "$mock" "$home"
	chmod 0700 "$home"
	printf '%s\n' 'one-time-token' >"$token"
	chmod 0600 "$token"

	printf '%s\n' '#!/usr/bin/env bash' \
		'case "$1" in' \
		'  -s) echo Darwin ;;' \
		'  -m) echo arm64 ;;' \
		'  *) echo Darwin ;;' \
		'esac' >"$mock/uname"
	printf '%s\n' '#!/usr/bin/env bash' \
		'if [[ "$1" == "-f" && "$2" == "%u" ]]; then shift 2; exec '"$real_stat"' -c %u "$@"; fi' \
		'if [[ "$1" == "-f" && "$2" == "%Lp" ]]; then shift 2; exec '"$real_stat"' -c %a "$@"; fi' \
		'exec '"$real_stat"' "$@"' >"$mock/stat"
	printf '%s\n' '#!/usr/bin/env bash' \
		'printf "%s\n" "$*" >>"$LAUNCHCTL_TEST_LOG"' \
		'case "$1" in' \
		'  bootout) [[ -f "$LAUNCHCTL_TEST_STATE" ]] || exit 1 ;;' \
		'  bootstrap) touch "$LAUNCHCTL_TEST_STATE" ;;' \
		'esac' \
		'exit 0' >"$mock/launchctl"
	printf '%s\n' '#!/usr/bin/env bash' \
		'printf "%s\n" "$*" >>"$AGENT_TEST_LOG"' \
		'case "$1" in' \
		'  version) echo test-version ;;' \
		'  enroll) mkdir -p "$HOME/Library/Application Support/clawctl"; printf "{}\n" >"$HOME/Library/Application Support/clawctl/agent.json"; chmod 0600 "$HOME/Library/Application Support/clawctl/agent.json" ;;' \
		'  verify) echo "Hub ready: fixture" ;;' \
		'  *) exit 1 ;;' \
		'esac' >"$fixture/clawctl-agent"
	chmod 0755 "$mock/uname" "$mock/stat" "$mock/launchctl" "$fixture/clawctl-agent"
	cp "$ROOT/ops/clawctl-agent.plist" "$fixture/clawctl-agent.plist"
	install_macos="$fixture/install-agent-macos.sh"
	cp "$INSTALL_AGENT_MACOS" "$install_macos"
	chmod 0755 "$install_macos"

	args=(--hub http://100.64.0.1:8787 --token-file "$token" --binary "$fixture/clawctl-agent")
	if [[ "$layout" == keyed ]]; then
		printf '%s\n' 'http://100.64.0.1:8787' >"$fixture/hub-url"
		args=()
	fi
	HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$log" \
		LAUNCHCTL_TEST_LOG="$log" LAUNCHCTL_TEST_STATE="$fixture/launchd-state" \
		PATH="$mock:$PATH" "$install_macos" "${args[@]}" || return
	[[ -f "$home/Library/LaunchAgents/com.clawctl.agent.plist" ]] || return 91
	! grep -Fq '@@' "$home/Library/LaunchAgents/com.clawctl.agent.plist" || return 92
	grep -Fq "<string>$home/.local/bin/clawctl-agent</string>" "$home/Library/LaunchAgents/com.clawctl.agent.plist" || return 93
	grep -Fq "<string>$home/Library/Logs/clawctl/agent.log</string>" "$home/Library/LaunchAgents/com.clawctl.agent.plist" || return 94
	[[ -x "$home/.local/bin/clawctl-agent" ]] || return 95
	[[ -f "$home/Library/Application Support/clawctl/agent.json" ]] || return 96
	grep -Fq 'enroll --hub http://100.64.0.1:8787 --token-file' "$log" || return 97
	grep -Fq 'verify --hub http://100.64.0.1:8787 --since ' "$log" || return 98
	grep -Fq 'bootstrap gui/' "$log" || return 99
	grep -Fq 'kickstart -k gui/' "$log" || return 100
	if [[ "$layout" == keyed ]]; then
		grep -Fq "enroll --hub http://100.64.0.1:8787 --token-file $token" "$log" || return 101
		[[ ! -e "$token" ]] || return 102
	else
		[[ -f "$token" ]] || return 103
	fi
}

macos_installer_rejects_linux_fixture() {
	local fixture="$TMP/macos-installer-rejects-linux" mock
	mock="$fixture/mock"
	mkdir -p "$mock"
	printf '%s\n' '#!/usr/bin/env bash' '[[ "$1" == "-s" ]] && echo Linux || echo arm64' >"$mock/uname"
	chmod 0755 "$mock/uname"
	HOME="$fixture/home" USER="fixture-user" PATH="$mock:$PATH" \
		"$INSTALL_AGENT_MACOS" --hub http://100.64.0.1:8787
}

linux_installer_names_macos_fixture() {
	local fixture="$TMP/linux-installer-names-macos" mock
	mock="$fixture/mock"
	mkdir -p "$mock"
	printf '%s\n' '#!/usr/bin/env bash' '[[ "$1" == "-s" ]] && echo Darwin || echo arm64' >"$mock/uname"
	chmod 0755 "$mock/uname"
	HOME="$fixture/home" USER="fixture-user" PATH="$mock:$PATH" \
		"$INSTALL_AGENT" --hub http://100.64.0.1:8787
}

# Root install with --user ACCOUNT: absent-agent does not exist, root does.
install_agent_user_account_fixture() {
	local account=$1 fixture="$TMP/install-agent-user-$1" mock install_agent
	mock="$fixture/mock"
	install_agent="$fixture/install-agent.sh"
	mkdir -p "$mock"
	# Exercise the root path without running as root.
	sed 's/\[\[ $EUID == 0 \&\&/[[ 0 == 0 \&\&/' "$INSTALL_AGENT" >"$install_agent"
	chmod 0755 "$install_agent"
	printf '%s\n' '#!/usr/bin/env bash' \
		'case ${!#} in' \
		"  absent-agent) echo \"id: 'absent-agent': no such user\" >&2; exit 1 ;;" \
		'  root) echo 0 ;;' \
		'  *) exit 95 ;;' \
		'esac' >"$mock/id"
	chmod 0755 "$mock/id"
	HOME="$fixture/home" USER="fixture-user" PATH="$mock:$PATH" \
		"$install_agent" --user "$account" --hub http://100.64.0.1:8787
}

# A HOME that is not the account's passwd home, or a home another account owns,
# stops the installer before it writes a file or calls sudo.
agent_installer_home_fixture() (
	local fixture="$TMP/agent-installer-home-$1" mock home passwd_home rc=0
	mock="$fixture/mock"
	rm -rf "$fixture"
	mkdir -p "$mock" "$fixture/home" "$fixture/passwd-home"
	chmod 0700 "$fixture/home" "$fixture/passwd-home"
	case "$1" in
		caller-home) home="$fixture/home" passwd_home="$fixture/passwd-home" ;;
		unowned-home) home=/etc passwd_home=/etc ;;
		*) return 99 ;;
	esac
	printf '%s\n' '#!/usr/bin/env bash' 'printf "sudo %s\n" "$*" >>"$AGENT_TEST_LOG"' >"$mock/sudo"
	printf '#!/usr/bin/env bash\nprintf "fixture:x:%%s:%%s::%%s:/bin/bash\\n" "$(id -u)" "$(id -g)" "$AGENT_TEST_HOME"\n' >"$mock/getent"
	chmod 0755 "$mock/sudo" "$mock/getent"
	HOME="$home" USER="fixture-user" AGENT_TEST_LOG="$fixture/calls" AGENT_TEST_HOME="$passwd_home" PATH="$mock:$PATH" \
		CLAWCTL_SYSTEM_BIN_DIR="$fixture/system-bin" CLAWCTL_SYSTEM_UNIT_DIR="$fixture/system-unit" \
		"$INSTALL_AGENT" --hub http://100.64.0.1:8787 >"$fixture/output" 2>&1 || rc=$?
	[[ ! -e "$fixture/calls" && ! -e "$fixture/system-bin" && ! -e "$fixture/system-unit" ]] || return 98
	[[ -z "$(find "$fixture/home" "$fixture/passwd-home" -mindepth 1 -print -quit)" ]] || return 97
	cat "$fixture/output"
	return "$rc"
)

# Write the smallest agent binary whose header the publisher accepts for OS/ARCH.
write_agent_stub() {
	local os=$1 arch=$2 out=$3 payload=${4:-one} machine
	case "$os:$arch" in
		linux:amd64) machine='\076\000' ;;
		linux:arm64) machine='\267\000' ;;
		darwin:amd64) machine='\007\000\000\001' ;;
		darwin:arm64) machine='\014\000\000\001' ;;
		windows:amd64) machine='\144\206' ;;
		windows:arm64) machine='\144\252' ;;
		*) return 99 ;;
	esac
	case "$os" in
		linux)
			printf '\177ELF\002\001'
			printf '\000%.0s' {1..12}
			printf '%b%s' "$machine" "$payload"
			;;
		darwin)
			printf '\317\372\355\376%b\000\000\000\000\002\000\000\000' "$machine"
			printf '\000%.0s' {1..16}
			;;
		windows)
			printf 'MZ'
			printf '\000%.0s' {1..58}
			printf '\200\000\000\000'
			printf '\000%.0s' {1..64}
			printf 'PE\000\000%b' "$machine"
			printf '\000%.0s' {1..16}
			printf '\002\000'
			;;
	esac >"$out"
}

# Pack STAGE into OUT with the entries ops/agent-bundle-layout.txt lists for OS.
pack_layout_bundle() {
	local os=$1 stage=$2 out=$3
	local -a entries
	mapfile -t entries < <(awk -v os="$os" '$1 == os { print $3 }' "$AGENT_BUNDLE_LAYOUT")
	tar --mtime='UTC 1970-01-01' --owner=0 --group=0 --numeric-owner -cf - -C "$stage" "${entries[@]}" |
		gzip -n >"$out"
}

make_publisher_bundle_fixture() {
	local source_dir=$1 arch=$2 version=$3 payload=${4:-one} stage="$1/stage-$2" mode entry source
	rm -rf "$stage"
	while read -r _ mode entry source; do
		mkdir -p "$(dirname "$stage/$entry")"
		case "$source" in
			@version) printf '%s\n' "$version" >"$stage/$entry" ;;
			@agent) write_agent_stub linux "$arch" "$stage/$entry" "$payload" || return ;;
			*) cp "$ROOT/$source" "$stage/$entry" ;;
		esac
		chmod "$mode" "$stage/$entry"
	done < <(awk '$1 == "linux"' "$AGENT_BUNDLE_LAYOUT")
	pack_layout_bundle linux "$stage" "$source_dir/clawctl-agent-bootstrap-linux-$arch.tar.gz"
}

non_elf_agent_bundle_publisher_fixture() {
	local fixture="$TMP/agent-bundle-publisher-non-elf"
	local source_dir="$fixture/source" state_dir="$fixture/state" version=fixture-non-elf
	local stage="$source_dir/stage-amd64"
	mkdir -p "$source_dir" "$state_dir"
	chmod 0700 "$state_dir"
	make_publisher_bundle_fixture "$source_dir" amd64 "$version" one || return
	make_publisher_bundle_fixture "$source_dir" arm64 "$version" one || return
	{
		printf '\317\372\355\376'
		printf '\000%.0s' {1..16}
	} >"$stage/clawctl-agent"
	chmod 0755 "$stage/clawctl-agent"
	pack_layout_bundle linux "$stage" "$source_dir/clawctl-agent-bootstrap-linux-amd64.tar.gz"
	"$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir"
}

wrong_arch_agent_bundle_publisher_fixture() {
	local fixture="$TMP/agent-bundle-publisher-wrong-arch"
	local source_dir="$fixture/source" state_dir="$fixture/state" version=fixture-wrong-arch
	mkdir -p "$source_dir" "$state_dir"
	chmod 0700 "$state_dir"
	make_publisher_bundle_fixture "$source_dir" amd64 "$version" one || return
	make_publisher_bundle_fixture "$source_dir" arm64 "$version" one || return
	# 檔名仍是 amd64，但 payload 的 ELF e_machine 明確標成 arm64。
	make_publisher_bundle_fixture "$source_dir" amd64 "$version" one || return
	printf '\267\000' | dd of="$source_dir/stage-amd64/clawctl-agent" bs=1 seek=18 conv=notrunc status=none || return
	pack_layout_bundle linux "$source_dir/stage-amd64" "$source_dir/clawctl-agent-bootstrap-linux-amd64.tar.gz"
	"$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir"
}

agent_bundle_publisher_fixture() {
	local fixture="$TMP/agent-bundle-publisher" source_dir state_dir version=publisher-test
	rm -rf "$fixture"
	mkdir -p "$fixture/source" "$fixture/state"
	chmod 0700 "$fixture/state"
	source_dir="$fixture/source"
	state_dir="$fixture/state"
	make_publisher_bundle_fixture "$source_dir" amd64 "$version" one || return
	make_publisher_bundle_fixture "$source_dir" arm64 "$version" one || return
	"$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir" || return
	"$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir" || return
	local release="$state_dir/agent-bootstrap/$version"
	[[ -f "$release/clawctl-agent-bootstrap-linux-amd64.tar.gz" &&
	   -f "$release/clawctl-agent-bootstrap-linux-arm64.tar.gz" &&
	   -f "$release/SHA256SUMS" && "$(stat -c '%a' "$release")" == 700 ]] || return 91
	make_publisher_bundle_fixture "$source_dir" amd64 "$version" two || return
	if "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir"; then
		return 92
	fi
	return 0
}

make_darwin_publisher_bundle_fixture() {
	local source_dir=$1 arch=$2 version=$3 defect=${4:-valid} stage="$1/darwin-$2"
	mkdir -p "$stage"
	printf '%s\n' "$version" >"$stage/VERSION"
	write_agent_stub darwin "$arch" "$stage/clawctl-agent" || return
	cp "$ROOT/ops/clawctl-agent.plist" "$stage/clawctl-agent.plist"
	cp "$INSTALL_AGENT_MACOS" "$stage/install-agent-macos.sh"
	case "$defect" in
		wrong-arch) printf '\000\000\000\000' | dd of="$stage/clawctl-agent" bs=1 seek=4 conv=notrunc status=none ;;
		non-executable) printf '\006\000\000\000' | dd of="$stage/clawctl-agent" bs=1 seek=12 conv=notrunc status=none ;;
		elf) printf '\177ELF' | dd of="$stage/clawctl-agent" bs=1 conv=notrunc status=none ;;
		plist) printf '[Unit]\n' >"$stage/clawctl-agent.plist" ;;
		installer) printf '#!/bin/sh\nexit 0\n' >"$stage/install-agent-macos.sh" ;;
		version) printf 'another-version\n' >"$stage/VERSION" ;;
	esac
	chmod 0644 "$stage/VERSION" "$stage/clawctl-agent.plist"
	chmod 0755 "$stage/clawctl-agent" "$stage/install-agent-macos.sh"
	pack_layout_bundle darwin "$stage" "$source_dir/clawctl-agent-bootstrap-darwin-$arch.tar.gz"
}

darwin_publisher_fixture() {
	local mode=$1 fixture="$TMP/darwin-publisher-$1" version=darwin-publisher
	local source_dir="$fixture/source" state_dir="$fixture/state" temp_dir="$fixture/tmp" release
	mkdir -p "$source_dir" "$state_dir" "$temp_dir"
	chmod 0700 "$state_dir"
	make_publisher_bundle_fixture "$source_dir" amd64 "$version" || return
	make_publisher_bundle_fixture "$source_dir" arm64 "$version" || return
	make_darwin_publisher_bundle_fixture "$source_dir" amd64 "$version" "$mode" || return
	if [[ "$mode" != partial ]]; then
		make_darwin_publisher_bundle_fixture "$source_dir" arm64 "$version" || return
	fi
	if [[ "$mode" == symlink ]]; then
		mv "$source_dir/clawctl-agent-bootstrap-darwin-arm64.tar.gz" "$source_dir/linked.tar.gz"
		ln -s linked.tar.gz "$source_dir/clawctl-agent-bootstrap-darwin-arm64.tar.gz"
	fi
	release="$state_dir/agent-bootstrap/$version"
	if [[ "$mode" == valid || "$mode" == membership || "$mode" == changed || "$mode" == existing-partial ]]; then
		TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir" || return
		[[ "$(wc -l <"$release/SHA256SUMS")" == 4 ]] || return 91
		(cd "$release" && sha256sum -c SHA256SUMS) || return
		TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir" || return
		local before
		before=$(sha256sum "$release"/*)
		case "$mode" in
			membership) rm "$source_dir"/clawctl-agent-bootstrap-darwin-*.tar.gz ;;
			changed)
				printf '\001' | dd of="$source_dir/darwin-amd64/clawctl-agent" bs=1 seek=20 conv=notrunc status=none
				pack_layout_bundle darwin "$source_dir/darwin-amd64" "$source_dir/clawctl-agent-bootstrap-darwin-amd64.tar.gz"
				;;
			existing-partial)
				rm "$release/clawctl-agent-bootstrap-darwin-arm64.tar.gz"
				before=$(sha256sum "$release"/*)
				;;
		esac
		if [[ "$mode" != valid ]]; then
			if TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir"; then return 92; fi
			[[ "$(sha256sum "$release"/*)" == "$before" ]] || return 93
		fi
	else
		if TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir"; then return 94; fi
		[[ ! -e "$release" ]] || return 95
	fi
	[[ -z "$(ls -A "$temp_dir")" ]] || return 96
}

make_windows_publisher_bundle_fixture() {
	local source_dir=$1 arch=$2 version=$3 defect=${4:-valid} stage="$1/windows-$2"
	mkdir -p "$stage"
	printf '%s\n' "$version" >"$stage/VERSION"
	write_agent_stub windows "$arch" "$stage/clawctl-agent.exe" || return
	cp "$AGENT_TASK_XML" "$stage/clawctl-agent.task.xml"
	cp "$INSTALL_AGENT_WINDOWS" "$stage/install-agent-windows.ps1"
	case "$defect" in
		wrong-arch) printf '\000\000' | dd of="$stage/clawctl-agent.exe" bs=1 seek=132 conv=notrunc status=none ;;
		non-executable) printf '\000\000' | dd of="$stage/clawctl-agent.exe" bs=1 seek=150 conv=notrunc status=none ;;
		dll) printf '\002\040' | dd of="$stage/clawctl-agent.exe" bs=1 seek=150 conv=notrunc status=none ;;
		elf) printf '\177ELF' | dd of="$stage/clawctl-agent.exe" bs=1 conv=notrunc status=none ;;
		task) printf '[Unit]\n' >"$stage/clawctl-agent.task.xml" ;;
		installer) printf '#!/bin/sh\nexit 0\n' >"$stage/install-agent-windows.ps1" ;;
		version) printf 'another-version\n' >"$stage/VERSION" ;;
	esac
	chmod 0644 "$stage/VERSION" "$stage/clawctl-agent.task.xml"
	chmod 0755 "$stage/clawctl-agent.exe" "$stage/install-agent-windows.ps1"
	pack_layout_bundle windows "$stage" "$source_dir/clawctl-agent-bootstrap-windows-$arch.tar.gz"
}

windows_publisher_fixture() {
	local mode=$1 fixture="$TMP/windows-publisher-$1" version=windows-publisher
	local source_dir="$fixture/source" state_dir="$fixture/state" temp_dir="$fixture/tmp" release
	mkdir -p "$source_dir" "$state_dir" "$temp_dir"
	chmod 0700 "$state_dir"
	make_publisher_bundle_fixture "$source_dir" amd64 "$version" || return
	make_publisher_bundle_fixture "$source_dir" arm64 "$version" || return
	make_windows_publisher_bundle_fixture "$source_dir" amd64 "$version" "$mode" || return
	if [[ "$mode" != partial ]]; then
		make_windows_publisher_bundle_fixture "$source_dir" arm64 "$version" || return
	fi
	if [[ "$mode" == symlink ]]; then
		mv "$source_dir/clawctl-agent-bootstrap-windows-arm64.tar.gz" "$source_dir/linked.tar.gz"
		ln -s linked.tar.gz "$source_dir/clawctl-agent-bootstrap-windows-arm64.tar.gz"
	fi
	release="$state_dir/agent-bootstrap/$version"
	if [[ "$mode" == valid || "$mode" == membership || "$mode" == changed || "$mode" == existing-partial ]]; then
		TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir" || return
		[[ "$(wc -l <"$release/SHA256SUMS")" == 4 ]] || return 91
		(cd "$release" && sha256sum -c SHA256SUMS) || return
		TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir" || return
		local before
		before=$(sha256sum "$release"/*)
		case "$mode" in
			membership) rm "$source_dir"/clawctl-agent-bootstrap-windows-*.tar.gz ;;
			changed)
				printf '\001' | dd of="$source_dir/windows-amd64/clawctl-agent.exe" bs=1 seek=20 conv=notrunc status=none
				pack_layout_bundle windows "$source_dir/windows-amd64" "$source_dir/clawctl-agent-bootstrap-windows-amd64.tar.gz"
				;;
			existing-partial)
				rm "$release/clawctl-agent-bootstrap-windows-arm64.tar.gz"
				before=$(sha256sum "$release"/*)
				;;
		esac
		if [[ "$mode" != valid ]]; then
			if TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir"; then return 92; fi
			[[ "$(sha256sum "$release"/*)" == "$before" ]] || return 93
		fi
	else
		if TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$source_dir" --state-dir "$state_dir"; then return 94; fi
		[[ ! -e "$release" ]] || return 95
	fi
	[[ -z "$(ls -A "$temp_dir")" ]] || return 96
}

# Build all six bundles with the real builder. It writes to <root>/build, so
# run a copy of ops/ under a fixture root instead of the checkout.
build_fixture_bundles() {
	local root=$1 version=$2 os arch
	mkdir -p "$root/build"
	cp -R "$ROOT/ops" "$root/ops"
	for os in linux darwin windows; do
		for arch in amd64 arm64; do
			write_agent_stub "$os" "$arch" "$root/build/clawctl-agent-$os-$arch" || return
		done
		"$root/ops/build-agent-bundles.sh" "$version" "$os" >/dev/null || return
	done
}

built_bundles_publish_fixture() {
	local fixture="$TMP/built-bundles-publish" version=built-bundles
	local root="$fixture/root" state_dir="$fixture/state" temp_dir="$fixture/tmp" release name
	mkdir -p "$state_dir" "$temp_dir"
	chmod 0700 "$state_dir"
	build_fixture_bundles "$root" "$version" || return
	TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$root/build" --state-dir "$state_dir" || return
	release="$state_dir/agent-bootstrap/$version"
	[[ "$(wc -l <"$release/SHA256SUMS")" == 6 ]] || return 91
	(cd "$release" && sha256sum --quiet -c SHA256SUMS) || return 92
	for name in "$root"/build/clawctl-agent-bootstrap-*.tar.gz; do
		cmp -s "$name" "$release/${name##*/}" || return 93
	done
	[[ -z "$(ls -A "$temp_dir")" ]] || return 94
}

# Check helper files separately from the unchanged agent archives. Exercise
# the smoke check on a local image tree, without a container runtime.
helper_release_fixture() (
	local mode=$1 fixture="$TMP/helpers-$1" version=helpers
	local build="$fixture/root/build" state="$fixture/state" seed="$fixture/seed"
	local dir="$seed/agent-bootstrap/$version" name os arch suffix
	local image_test="$ROOT/ops/docker/test-agent-bootstrap-image.sh"
	local -a publish=("$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$build" --state-dir "$state")
	mkdir -p "$dir" "$state" "$fixture/bin"
	chmod 0700 "$state"
	printf '#!/bin/sh\nexit 0\n' >"$fixture/bin/chown"
	chmod 0755 "$fixture/bin/chown"
	local -a init=(env PATH="$fixture/bin:$PATH" CLAWCTL_DATA="$fixture/data" CLAWCTL_SEED="$seed"
		CLAWCTL_VERSION="$version" sh "$ROOT/ops/docker/hub-data-init.sh")
	# shellcheck disable=SC1090
	source <(sed -n '/^check_bundle_tree() ($/,/^)/p' "$ROOT/ops/docker/smoke-build.sh")
	build_fixture_bundles "$fixture/root" "$version" || return
	cp "$build"/clawctl-agent-bootstrap-* "$dir/"
	(cd "$dir" && sha256sum -- clawctl-agent-bootstrap-{linux,windows,darwin}-{amd64,arm64}.tar.gz >SHA256SUMS) || return
	if [[ $mode == absent ]]; then
		"${publish[@]}" && "${init[@]}" && check_bundle_tree "$dir" || return 91
		if bash "$image_test" "$dir"; then return 92; fi
		return 0
	fi
	for os in linux windows darwin; do
		suffix=''
		if [[ $os == windows ]]; then suffix=.exe; fi
		for arch in amd64 arm64; do
			name="clawctl-policy-helper-$os-$arch"
			write_agent_stub "$os" "$arch" "$build/$name" || return
			chmod 0755 "$build/$name"
			install -m 0644 "$build/$name" "$dir/$name$suffix"
			(cd "$dir" && sha256sum "$name$suffix" >>SHA256SUMS) || return
		done
	done
	case $mode in
		partial|symlink|directory)
			for name in "$build/clawctl-policy-helper-windows-arm64" "$dir/clawctl-policy-helper-windows-arm64.exe"; do
				mv "$name" "$name.saved"
				case $mode in
					symlink) ln -s "$name.saved" "$name" ;;
					directory) mkdir "$name" ;;
				esac
			done
			if "${publish[@]}"; then return 93; fi
			if "${init[@]}"; then return 94; fi
			if check_bundle_tree "$dir"; then return 95; fi
			if bash "$image_test" "$dir"; then return 96; fi
			;;
		valid|independent)
			if [[ $mode == independent ]]; then
				rm "$build"/clawctl-agent-bootstrap-darwin-* "$dir"/clawctl-agent-bootstrap-darwin-*
				rm "$build"/clawctl-policy-helper-linux-* "$dir"/clawctl-policy-helper-linux-*
				sed -i '/bootstrap-darwin-/d; /helper-linux-/d' "$dir/SHA256SUMS"
				check_bundle_tree "$dir" || return 97
			else
				check_bundle_tree "$dir" && bash "$image_test" "$dir" || return 97
			fi
			"${publish[@]}" && "${publish[@]}" && "${init[@]}" && "${init[@]}" || return 98
			for name in "$state/agent-bootstrap/$version" "$fixture/data/agent-bootstrap/$version"; do
				(cd "$name" && sha256sum --quiet -c SHA256SUMS) || return 99
				for helper in "$dir"/clawctl-policy-helper-*; do
					cmp "$helper" "$name/${helper##*/}" || return 100
					[[ $(stat -c %a "$name/${helper##*/}") == 644 ]] || return 101
					grep -Fq "  ${helper##*/}" "$name/SHA256SUMS" || return 102
				done
			done
			;;
	esac
)

# Repack the real Linux amd64 bundle with one bad entry; nothing may publish.
bad_entry_bundle_publish_fixture() {
	local mode=$1 fixture="$TMP/bad-entry-bundle-$1" version=bad-entry
	local root="$fixture/root" state_dir="$fixture/state" temp_dir="$fixture/tmp" stage="$fixture/stage"
	local bundle="$fixture/root/build/clawctl-agent-bootstrap-linux-amd64.tar.gz"
	local -a entries
	mkdir -p "$state_dir" "$temp_dir" "$stage"
	chmod 0700 "$state_dir"
	build_fixture_bundles "$root" "$version" || return
	tar -xzf "$bundle" -C "$stage" || return
	mapfile -t entries < <(tar -tzf "$bundle")
	case "$mode" in
		extra) printf 'extra\n' >"$stage/fleet-apply/extra"; entries+=(fleet-apply/extra) ;;
		traversal) printf 'escape\n' >"$fixture/escape"; entries+=(../escape) ;;
		absolute) printf 'absolute\n' >"$fixture/absolute"; entries+=("$fixture/absolute") ;;
		symlink) ln -sf /etc/passwd "$stage/${entries[-1]}" ;;
		missing) unset 'entries[-1]' ;;
		*) return 99 ;;
	esac
	tar -P --mtime='UTC 1970-01-01' --owner=0 --group=0 --numeric-owner -cf - -C "$stage" "${entries[@]}" |
		gzip -n >"$bundle"
	if TMPDIR="$temp_dir" "$PUBLISH_AGENT_BUNDLES" --version "$version" --source-dir "$root/build" --state-dir "$state_dir"; then
		return 90
	fi
	[[ ! -e "$state_dir/agent-bootstrap/$version" ]] || return 91
	[[ -z "$(ls -A "$temp_dir")" ]] || return 92
	return 1
}

# Exercise the forward path, including the publisher, swap and automatic
# restore. The service double reads the installed binary and checks the
# release it would serve on every start, including rollback.
upgrade_bundle_fixture() (
	local mode=$1 fixture candidate name status i=0
	local -a attempts=(new)
	fixture=$(mktemp -d "$TMP/upgrade-bundles.XXXXXX") || return
	cd "$fixture" || return
	export LC_ALL=C
	unset CLAWCTL_KEEP_AGENT_BUNDLES
	local state="$fixture/.local/share/clawctl" bin="$fixture/.local/bin/clawctl-hub"
	local releases="$state/agent-bootstrap"
	mkdir -p "$state" .local/bin build || return
	chmod 0700 "$state" || return
	ln -s "$ROOT/ops" ops || return
	printf '#!/bin/sh\necho previous\n' >"$bin"
	chmod +x "$bin" || return
	for name in previous oldest older recent latest; do
		if [[ $name == previous ]]; then
			make_publisher_bundle_fixture "$fixture/build" amd64 previous || return
			make_publisher_bundle_fixture "$fixture/build" arm64 previous || return
			"$PUBLISH_AGENT_BUNDLES" --version previous --source-dir "$fixture/build" --state-dir "$state" >/dev/null || return
		else
			mkdir "$releases/$name" || return
			touch "$releases/$name/SHA256SUMS" || return
		fi
		touch -d "@$((1000000000 + i))" "$releases/$name" || return
		i=$((i + 1))
	done

	# As in verify_fixture, run the script's own functions with local doubles.
	# Start after the canonical-home gate, with every path under the fixture.
	{
		echo 'set -euo pipefail'
		sed -n '/^BIN=/,/^# ====\+ --rollback/p' "$UPGRADE_HUB"
		cat <<'SH'
git() { if [[ $1 == describe ]]; then echo "$candidate"; fi; }
make() { printf '#!/bin/sh\necho %s\n' "$candidate" >build/clawctl-hub; }
verify_systemd_unit_contract() { :; }
verify_upgrade_protocol() { :; }
run_operator_auth_preflight() { :; }
write_operator_discovery() { :; }
begin_upgrade_maintenance() { touch "$MAINTENANCE_MARKER"; }
assert_no_hub_process() { :; }
systemctl() { :; }
sleep() { :; }
verify() {
  [[ $("$BIN" version) == "$1" ]] || return 1
  (cd "$STATE_DIR/agent-bootstrap/$1" && sha256sum -c SHA256SUMS) || return 1
  echo "$1" >>verified
  [[ $1 != bad* ]]
}
SH
		sed -n '/^VERSION=/,$p' "$UPGRADE_HUB"
	} >upgrade.sh || return

	case "$mode" in
		success) echo '0 active=new verified=new releases=latest,new,previous,recent' >expected ;;
		rollback)
			attempts=(bad1)
			echo '1 active=previous verified=bad1,previous releases=bad1,latest,older,oldest,previous,recent' >expected ;;
		retries)
			attempts=(bad1 bad2 bad3 new)
			cat >expected <<'EXPECTED'
1 active=previous verified=bad1,previous releases=bad1,latest,older,oldest,previous,recent
1 active=previous verified=bad2,previous releases=bad1,bad2,latest,older,oldest,previous,recent
1 active=previous verified=bad3,previous releases=bad1,bad2,bad3,latest,older,oldest,previous,recent
0 active=new verified=new releases=bad2,bad3,new,previous
EXPECTED
			;;
		zero)
			export CLAWCTL_KEEP_AGENT_BUNDLES=0
			echo '0 active=new verified=new releases=new,previous' >expected ;;
		unknown)
			printf '#!/bin/sh\necho unavailable >&2\nexit 1\n' >"$bin"
			echo '0 active=new verified=new releases=latest,new,recent' >expected ;;
		invalid)
			export CLAWCTL_KEEP_AGENT_BUNDLES=51
			echo '0 active=new verified=new releases=latest,new,older,oldest,previous,recent' >expected ;;
		failure)
			mkdir bin || return
			cat >bin/rm <<'SH'
#!/bin/sh
for arg do
  case $arg in */older) exit 1 ;; esac
done
exec /bin/rm "$@"
SH
			chmod +x bin/rm || return
			echo '0 active=new verified=new releases=latest,new,older,previous,recent' >expected ;;
	esac
	for candidate in "${attempts[@]}"; do
		make_publisher_bundle_fixture "$fixture/build" amd64 "$candidate" || return
		make_publisher_bundle_fixture "$fixture/build" arm64 "$candidate" || return
		: >verified
		status=0
		PATH="$fixture/bin:$PATH" HOME="$fixture" candidate="$candidate" bash upgrade.sh >out 2>err || status=$?
		printf '%s active=%s verified=%s releases=' "$status" "$("$bin" version)" "$(paste -sd, verified)" >>actual
		find "$releases" -mindepth 1 -maxdepth 1 -printf '%f\n' | sort | paste -sd, >>actual || return
		if [[ $candidate == bad* ]]; then
			touch -d "@100000001${candidate#bad}" "$releases/$candidate" || return
		fi
	done
	diff -u expected actual || return
	if [[ $mode == invalid || $mode == failure ]]; then
		[[ $(wc -l <err) == 1 ]] || return 1
	fi
)

for compose in docker-compose.yml docker-compose.autopilot.yml; do
	run sed -n '/^  hub-data-init:$/,/^  hub:$/p' "$ROOT/ops/docker/$compose"
	expect "$compose passes bundle retention to init" 0 has 'CLAWCTL_KEEP_AGENT_BUNDLES:'
done
run grep -Fc 'COPY ops/prune-agent-bundles.sh /usr/local/bin/prune-agent-bundles.sh' "$ROOT/ops/docker/Dockerfile"
expect 'both init images include bundle retention' 0 test "$output" = 2
run grep -Fq 'CLAWCTL_KEEP_AGENT_BUNDLES=' "$ROOT/ops/fly/entrypoint.sh"
expect 'Fly passes bundle retention to init' 0 is_silent

run bash "$ROOT/ops/test-prune-agent-bundles.sh"
expect 'agent bundle retention cases' 0 true
for retention_case in success rollback retries zero unknown invalid failure; do
	run upgrade_bundle_fixture "$retention_case"
	expect "Hub upgrade bundle retention: $retention_case" 0 is_silent
done

# --- Hub rollback：舊 binary 不得在看不懂新版 evidence ledger 時直接起來。
run bash -n "$UPGRADE_HUB"
expect 'upgrade-hub shell syntax valid' 0 is_silent

run bash -n "$INSTALL_HUB"
expect 'install-hub shell syntax valid' 0 is_silent

run bash -n "$INSTALL_AGENT"
expect 'install-agent shell syntax valid' 0 is_silent

run bash -n "$BUILD_AGENT_BUNDLES"
expect 'agent bundle builder shell syntax valid' 0 is_silent

for os in linux darwin windows; do
	entry=clawctl-policy-helper
	if [[ $os == windows ]]; then entry+=.exe; fi
	for arch in amd64 arm64; do
		file="clawctl-policy-helper-$os-$arch"
		run awk -v file="$file" -v entry="$entry" '
			$1 == file ".tar.gz" && $2 == file && $3 == entry && NF == 3 { count++ }
			END { exit count != 1 }
		' "$ROOT/ops/build-release-assets.sh"
		expect "release asset table lists $file.tar.gz with $entry" 0 is_silent
	done
done

run bash -n "$PUBLISH_AGENT_BUNDLES"
expect 'agent bundle publisher shell syntax valid' 0 is_silent

for helper_case in absent valid independent partial symlink directory; do
	run helper_release_fixture "$helper_case"
	expect "helper pairs in published releases, seeds and images: $helper_case" 0 true
done

run grep -F 'clawctl-policy-helper' "$ROOT/ops/join/join.sh" "$INSTALL_AGENT" "$UPGRADE_AGENT" "$AGENT_BUNDLE_LAYOUT"
expect 'Linux join, install, upgrade and bundle layout leave policy helper installation to an administrator' 1 is_silent

run agent_bundle_publisher_fixture
expect 'agent bundle publisher atomically admits one immutable complete release' 0 has 'different bytes'
run non_elf_agent_bundle_publisher_fixture
expect 'agent bundle publisher does not ship macOS binary as Linux agent' 1 has 'Invalid Agent ELF'
run wrong_arch_agent_bundle_publisher_fixture
expect 'agent bundle publisher does not ship arm64 binary as amd64' 1 has 'Agent architecture mismatch'

for darwin_case in valid partial wrong-arch non-executable elf plist installer version symlink membership changed existing-partial; do
	run darwin_publisher_fixture "$darwin_case"
	expect "Darwin publisher validates immutable release: $darwin_case" 0 true
done

for windows_case in valid partial wrong-arch non-executable dll elf task installer version symlink membership changed existing-partial; do
	run windows_publisher_fixture "$windows_case"
	expect "Windows publisher validates immutable release: $windows_case" 0 true
done

run built_bundles_publish_fixture
expect 'agent bundle publisher publishes every bundle the builder makes' 0 has 'Agent bootstrap built-bundles published.'

for bad_entry_case in extra traversal absolute symlink missing; do
	run bad_entry_bundle_publish_fixture "$bad_entry_case"
	expect "agent bundle publisher refuses a bundle entry outside the layout: $bad_entry_case" 1 \
		has "Nothing was published. Rebuild with 'make agent-bundles VERSION=bad-entry' and publish again."
done

run bash -n "$UPGRADE_AGENT"
expect 'upgrade-agent shell syntax valid' 0 is_silent

run grep -Fq 'build -buildvcs=false -trimpath' "$ROOT/Makefile"
expect 'release binaries exclude ambient VCS state from reproducible bytes' 0 is_silent

run grep -Fxq 'ReadWritePaths=@@CLAWCTL_AGENT_HOME@@' "$AGENT_UNIT"
expect 'agent unit makes the agent home writable as one mount' 0 is_silent

run grep -Fq 'User=@@CLAWCTL_AGENT_USER@@' "$AGENT_UNIT"
expect 'agent unit renders an explicit unprivileged service user' 0 is_silent

run grep -Fq 'WantedBy=multi-user.target' "$AGENT_UNIT"
expect 'agent unit is enabled by the system manager target' 0 is_silent

# The repeat-join branch can start an existing service before install setup.
sed -n '/^STEP="container runtime"$/,$p' "$INSTALL_AGENT" >"$TMP/agent-install"
run appears_before 'ensure_owned_directory "$RUNTIME_DIR" 0700' 'as_root systemctl restart clawctl-agent.service' "$TMP/agent-install"
expect 'agent install creates the private runtime root before service start' 0 is_silent

run appears_in_order3 'STEP="Tailscale install"' '"$BIN_FILE" enroll --hub "$HUB" --token-file "$TOKEN_FILE"' 'as_root systemctl restart clawctl-agent.service' "$TMP/agent-install"
expect 'agent install connects the dependency plane before enrollment and service start' 0 is_silent

run appears_in_order3 'https://tailscale.com/install.sh' 'as_root systemctl enable --now tailscaled.service' 'as_root tailscale up --auth-key="file:$TAILSCALE_KEY_FILE"' "$INSTALL_AGENT"
expect 'agent install provisions and starts Tailscale before joining the tailnet' 0 is_silent

run grep -Fq 'as_root tailscale up --auth-key="file:$TAILSCALE_KEY_FILE"' "$INSTALL_AGENT"
expect 'agent install keeps the Tailscale auth key out of argv' 0 is_silent

run appears_before 'as_root loginctl enable-linger "$AGENT_USER"' 'as_root systemctl restart clawctl-agent.service' "$TMP/agent-install"
expect 'agent install enables persistence before service start' 0 is_silent

run appears_in_order3 'as_root systemctl reset-failed clawctl-agent.service' 'as_root systemctl restart clawctl-agent.service' '"$BIN_FILE" verify --hub "$HUB" --since "$SERVICE_STARTED_AT" --timeout 2m' "$TMP/agent-install"
expect 'agent install resets the restart gate before start and requires a fresh Hub receipt' 0 is_silent

run appears_before '"$BIN_FILE" verify --hub' 'echo "Installed:' "$TMP/agent-install"
expect 'agent install loads the system unit before retiring the legacy user service' 0 is_silent

run appears_before '[[ "$AGENT_COUNT" == "1" ]]' 'echo "Installed: agent=$AGENT_VERSION tailscale=$TAILSCALE_IP service=active; execution follows the enrollment profile."' "$INSTALL_AGENT"
expect 'agent install publishes success only after exact process validation' 0 is_silent

run grep -E '⚠|temporary|暫時|disclaimer|可能缺少|可能需要' "$INSTALL_AGENT"
expect 'agent installer contains no defensive or temporary interface copy' 1 is_silent

# Home ancestors such as ~/.cache may be symlinks to another disk. The target
# must be a user-owned directory that is not group- or world-writable.
home_ancestor_symlink_fixture() {
	local fixture
	fixture=$(mktemp -d "$TMP/home-ancestor.XXXXXX")
	sed -n '/^ensure_home_ancestor() {/,/^}/p' "$INSTALL_AGENT" >"$fixture/fn.sh"
	grep -q 'readlink -f' "$fixture/fn.sh" || return 10
	mkdir -p "$fixture/home" "$fixture/data/cache" "$fixture/data/open" "$fixture/data/group"
	chmod 0755 "$fixture/data/cache"
	chmod 0777 "$fixture/data/open"
	chmod 0775 "$fixture/data/group"
	ln -s "$fixture/data/cache" "$fixture/home/.cache"
	ln -s "$fixture/data/open" "$fixture/home/.open"
	ln -s "$fixture/data/group" "$fixture/home/.group"
	ln -s "$fixture/data/missing" "$fixture/home/.dangling"
	: >"$fixture/data/file"
	ln -s "$fixture/data/file" "$fixture/home/.file"
	probe() {
		bash -c 'set -euo pipefail; AGENT_UID=$EUID; AGENT_USER=$(id -un); as_agent() { "$@"; }; fail() { echo "$1" >&2; exit 1; }; source "$1"; ensure_home_ancestor "$2"' _ "$fixture/fn.sh" "$1"
	}
	probe "$fixture/home/.cache" || return 11
	! probe "$fixture/home/.open" 2>/dev/null || return 12
	! probe "$fixture/home/.group" 2>/dev/null || return 13
	! probe "$fixture/home/.dangling" 2>/dev/null || return 14
	! probe "$fixture/home/.file" 2>/dev/null || return 15
	probe "$fixture/home/.new" && [[ -d "$fixture/home/.new" ]] || return 16
	probe "$fixture/home/.new" || return 17
	if [[ "$EUID" != 0 ]] && [[ -d /usr/share ]]; then
		ln -s /usr/share "$fixture/home/.foreign"
		! probe "$fixture/home/.foreign" 2>/dev/null || return 18
	fi
	return 0
}
run home_ancestor_symlink_fixture
expect "install-agent accepts a symlinked home ancestor only when its target is a private user-owned directory" 0 true

# ReadWritePaths entries reached through a symlinked home ancestor are rendered
# canonically. A leading "-" (the unit starts without that path) stays on the
# entry, whether the path resolves or is missing. Installer and upgrade agree.
unit_write_paths_fixture() {
	local fixture script code=19
	fixture=$(mktemp -d "$TMP/unit-write-paths.XXXXXX")
	mkdir -p "$fixture/home/.config/clawctl" "$fixture/data/cache/clawctl" "$fixture/data/openclaw"
	ln -s "$fixture/data/cache" "$fixture/home/.cache"
	ln -s "$fixture/data/openclaw" "$fixture/home/.openclaw"
	for script in "$INSTALL_AGENT" "$UPGRADE_AGENT"; do
		sed -n '/^resolve_unit_rw_paths() {/,/^}/p' "$script" >"$fixture/rw.sh"
		[[ -s "$fixture/rw.sh" ]] || return 22
		printf '[Service]\nReadWritePaths=%s %s %s -%s -%s\n' "$fixture/home/.config/clawctl" "$fixture/home/.cache/clawctl" "$fixture/home/.absent" \
			"$fixture/home/.openclaw" "$fixture/home/.config/systemd/user/openclaw-gateway.service.d" >"$fixture/unit"
		bash -c 'set -euo pipefail; source "$1"; resolve_unit_rw_paths "$2"' _ "$fixture/rw.sh" "$fixture/unit" || return "$code"
		grep -Fxq "ReadWritePaths=$(readlink -f "$fixture/home/.config/clawctl") $(readlink -f "$fixture/data/cache/clawctl") $fixture/home/.absent -$(readlink -f "$fixture/data/openclaw") -$fixture/home/.config/systemd/user/openclaw-gateway.service.d" "$fixture/unit" || return "$((code + 1))"
		code=23
	done
	grep -Fq 'resolve_unit_rw_paths "$rendered_unit"' "$ROOT/ops/upgrade-agent.sh" || return 21
	return 0
}
run unit_write_paths_fixture
expect 'agent install and upgrade render write paths canonically and keep a leading "-" on optional paths' 0 true
run agent_installer_complete_fixture root
expect 'root installer drops privileges for enrollment without password prompts' 0 has 'Installed: agent=test-version'
run agent_installer_complete_fixture
expect 'agent installer completes Tailscale, enrollment, service and Hub receipt in one run' 0 has 'Installed: agent=test-version tailscale=100.64.0.77 service=active; execution follows the enrollment profile.'

run macos_agent_installer_complete_fixture
expect 'macOS install script substitutes all placeholders in launchd plist' 0 true

run macos_agent_installer_complete_fixture keyed
expect 'macOS keyed package installs with no flags and removes its enroll-token' 0 has 'Embedded enroll-token removed after successful enrollment.'

run macos_installer_rejects_linux_fixture
expect 'macOS install script indicates which script to run on Linux' 1 has 'On Linux run ./install-agent.sh'

run linux_installer_names_macos_fixture
expect 'Linux install script indicates which script to run on macOS' 1 has 'ops/install-agent-macos.sh'

run install_agent_user_account_fixture absent-agent
expect 'root install names a --user account that does not exist and how to continue' 1 \
	test "$output" = 'Account absent-agent does not exist on this host. Create it, or run the command again with --user and an existing account.'
run install_agent_user_account_fixture root
expect 'root install refuses root as the --user account' 1 test "$output" = 'Choose a non-root agent account'
run agent_installer_home_fixture caller-home
expect 'agent installer refuses a HOME that is not the account passwd home' 1 \
	test "$output" = "HOME=$TMP/agent-installer-home-caller-home/home is not the home directory of $(id -un). Sign in as $(id -un) and run the installer again."
run agent_installer_home_fixture unowned-home
expect 'agent installer refuses a home the account does not own' 1 test "$output" = 'Choose an account that owns its home directory.'

upgrade_agent_sudo_fixture() (
  local mode=$1 fixture="$TMP/upgrade-sudo-$1" script
  mkdir -p "$fixture/home/.local/bin" "$fixture/home/.local/share/clawctl" "$fixture/home/.config/clawctl" "$fixture/home/.config/systemd/user"
  export HOME="$fixture/home" UPGRADE_SUDO_LOG="$fixture/sudo.log" UPGRADE_MODE="$mode"
  unset CLAWCTL_SYSTEM_BIN_DIR CLAWCTL_SYSTEM_UNIT_DIR
  printf '{}\n' >"$HOME/.config/clawctl/agent.json"
  chmod 0600 "$HOME/.config/clawctl/agent.json"
  touch "$HOME/.local/bin/clawctl-agent.new" "$HOME/.config/systemd/user/clawctl-hermes.service.new" "$HOME/.config/systemd/user/openclaw-gateway.service.new"
  cp "$AGENT_UNIT" "$HOME/.local/share/clawctl/clawctl-agent.service.new"
  # The account's passwd home: another folder, or a link to a folder the
  # account does not own, for the two refusals.
  export UPGRADE_PASSWD_HOME="$HOME"
  case "$mode" in
    caller-home) mkdir -p "$fixture/passwd-home"; UPGRADE_PASSWD_HOME="$fixture/passwd-home" ;;
    unowned-home) ln -s /etc "$fixture/etc-home"; HOME="$fixture/etc-home" UPGRADE_PASSWD_HOME="$fixture/etc-home" ;;
  esac
  eval "$(sed -n '/^agent_home_contract() {$/,/^upgrade_local() {$/p' "$UPGRADE_AGENT" | sed '$d')"
  # Run the actual remote body, which the local path also uses. Stop after the
  # service restart: the remaining checks concern Hub readiness, not sudo.
  script="$(remote_script)"
  # Isolate the host SELinux filesystem fallback as well as selinuxenabled.
  script="${script//\/sys\/fs\/selinux\/enforce/$fixture/selinux-enforce}"
  script="${script%%systemctl is-active --quiet clawctl-agent.service*}"
  sudo() {
    printf '%s\n' "$*" >>"$UPGRADE_SUDO_LOG"
    [[ $1 == -n ]] || return 90
    shift
    case "$*" in
      "true"|"install -d -m 0755 /usr/local/bin /etc/systemd/system"| \
      "install -m 0755 -o root -g root $HOME/.local/bin/clawctl-agent.new /usr/local/bin/clawctl-agent.new"| \
      "mv -f /usr/local/bin/clawctl-agent.new /usr/local/bin/clawctl-agent"| \
      "systemctl enable clawctl-agent.service"| \
      "systemctl reset-failed clawctl-agent.service"|"systemctl restart clawctl-agent.service"| \
      "systemctl status clawctl-agent.service") return 0 ;;
      "systemctl daemon-reload") [[ $UPGRADE_MODE != reload-failed ]] ;;
      "install -m 0644 $HOME/.local/share/clawctl/clawctl-agent.service.rendered /etc/systemd/system/clawctl-agent.service.new")
        cp "$HOME/.local/share/clawctl/clawctl-agent.service.rendered" "$UPGRADE_SUDO_LOG.unit"
        [[ $UPGRADE_MODE != identical && $UPGRADE_MODE != disabled && $UPGRADE_MODE != pending-reload && $UPGRADE_MODE != denied ]] ;;
      "mv -f /etc/systemd/system/clawctl-agent.service.new /etc/systemd/system/clawctl-agent.service")
        [[ $UPGRADE_MODE != mv-denied ]] ;;
      *) touch "$UPGRADE_SUDO_LOG.unexpected"; echo "Unexpected sudo arguments: $*" >&2; return 90 ;;
    esac
  }
  cmp() {
    [[ $# == 3 && $1 == -s && $2 == "$HOME/.local/share/clawctl/clawctl-agent.service.rendered" && $3 == /etc/systemd/system/clawctl-agent.service ]] || return 90
    [[ $UPGRADE_MODE == identical || $UPGRADE_MODE == disabled || $UPGRADE_MODE == pending-reload ]]
  }
  systemctl() {
    case "$*" in
      "is-enabled clawctl-agent.service")
        if [[ $UPGRADE_MODE == disabled ]]; then echo disabled; return 1; else echo enabled; fi ;;
      "show clawctl-agent.service -p LoadState --value") echo loaded ;;
      "show clawctl-agent.service -p NeedDaemonReload --value")
        if [[ $UPGRADE_MODE == pending-reload ]]; then echo yes; else echo no; fi ;;
      "show clawctl-agent.service -p FragmentPath --value") echo /etc/systemd/system/clawctl-agent.service ;;
      "show clawctl-agent.service -p User --value")
        if [[ $UPGRADE_MODE == load-mismatch ]]; then echo wrong-user; else echo agenttest; fi ;;
      "show clawctl-agent.service -p ProtectSystem --value") echo strict ;;
      "show clawctl-agent.service -p ProtectHome --value") echo read-only ;;
      *) echo "Unexpected systemctl arguments: $*" >&2; return 90 ;;
    esac
  }
  id() { case "$*" in -un) echo agenttest ;; -u) echo 1001 ;; *) return 90 ;; esac; }
  timeout() { [[ $# == 3 && $1 == 5 && $2 == "$HOME/.local/bin/clawctl-agent.new" && $3 == version ]] || return 90; echo test-version; }
  selinuxenabled() { return 1; }
  restorecon() { echo 'Unexpected restorecon' >&2; return 90; }
  getent() {
    [[ $# == 2 && $1 == passwd && $2 == agenttest ]] || return 90
    printf 'agenttest:x:1001:1001::%s:/bin/bash\n' "$UPGRADE_PASSWD_HOME"
  }
  export -f sudo cmp systemctl id timeout selinuxenabled restorecon getent
  local result=0 refusal
  if [[ $mode == caller-home || $mode == unowned-home ]]; then
    refusal="HOME is not the agent account's home directory: $HOME"
    [[ $mode == caller-home ]] || refusal="Agent home is not a directory the agent account owns: $HOME"
    # The preflight before any transfer and the remote body both stop before
    # sudo and before they create a folder.
    bash -s <<<"$(current_agent_contract)" >"$fixture/contract-output" 2>&1 && return 114
    [[ "$(cat "$fixture/contract-output")" == "$refusal" ]] || return 115
    bash -s test-version <<<"$script" >"$fixture/output" 2>&1 && return 116
    [[ "$(cat "$fixture/output")" == "$refusal" ]] || return 117
    [[ ! -e "$UPGRADE_SUDO_LOG" && ! -e "$fixture/home/.local/share/clawctl/openclaw" ]] || return 118
    return 0
  fi
  bash -s test-version <<<"$script" >"$fixture/output" 2>&1 || result=$?
  [[ ! -e "$UPGRADE_SUDO_LOG.unexpected" ]] || return 90
  if [[ $mode == denied || $mode == mv-denied || $mode == reload-failed || $mode == load-mismatch ]]; then
    [[ $result != 0 ]] || return 91
    # A refused/failed unit transition must leave the installed agent and the
    # running service untouched, including both binary staging and publication.
    ! grep -Fq 'install -m 0755 -o root -g root' "$UPGRADE_SUDO_LOG" || return 92
    ! grep -Fq 'mv -f /usr/local/bin/clawctl-agent.new' "$UPGRADE_SUDO_LOG" || return 93
    ! grep -Fq 'systemctl restart' "$UPGRADE_SUDO_LOG" || return 105
    [[ -f "$HOME/.local/bin/clawctl-agent.new" ]] || return 106
    [[ -f "$HOME/.config/systemd/user/clawctl-hermes.service.new" ]] || return 107
    if [[ $mode == denied || $mode == mv-denied ]]; then
      grep -Fq 'rerun' "$fixture/output" || return 108
      ! grep -Fq 'systemctl daemon-reload' "$UPGRADE_SUDO_LOG" || return 109
    fi
    return 0
  fi
  [[ $result == 0 ]] || { cat "$fixture/output"; return 94; }
  if [[ $mode == changed ]]; then
    grep -Fxq -- "-n install -m 0644 $HOME/.local/share/clawctl/clawctl-agent.service.rendered /etc/systemd/system/clawctl-agent.service.new" "$UPGRADE_SUDO_LOG" || return 95
    grep -Fxq -- '-n mv -f /etc/systemd/system/clawctl-agent.service.new /etc/systemd/system/clawctl-agent.service' "$UPGRADE_SUDO_LOG" || return 96
    grep -Fxq -- '-n systemctl daemon-reload' "$UPGRADE_SUDO_LOG" || return 97
    grep -Fq 'requires sudo authorization' "$fixture/output" || return 98
    appears_before '-n systemctl daemon-reload' '-n install -m 0755 -o root -g root' "$UPGRADE_SUDO_LOG" || return 110
    # The upgraded unit names the agent's home once, by its resolved path.
    grep -Fxq "ReadWritePaths=$(readlink -f "$HOME")" "$UPGRADE_SUDO_LOG.unit" || return 113
  else
    ! grep -Fq 'install -m 0644' "$UPGRADE_SUDO_LOG" || return 99
    ! grep -Fq '/etc/systemd/system/clawctl-agent.service.new' "$UPGRADE_SUDO_LOG" || return 100
    if [[ $mode == pending-reload ]]; then
      grep -Fxq -- '-n systemctl daemon-reload' "$UPGRADE_SUDO_LOG" || return 111
      appears_before '-n systemctl daemon-reload' '-n install -m 0755 -o root -g root' "$UPGRADE_SUDO_LOG" || return 112
    else
      ! grep -Fq 'systemctl daemon-reload' "$UPGRADE_SUDO_LOG" || return 101
    fi
  fi
  if [[ $mode == disabled ]]; then
    grep -Fxq -- '-n systemctl enable clawctl-agent.service' "$UPGRADE_SUDO_LOG" || return 102
  else
    ! grep -Fq 'systemctl enable' "$UPGRADE_SUDO_LOG" || return 103
  fi
  grep -Fxq -- '-n systemctl restart clawctl-agent.service' "$UPGRADE_SUDO_LOG" || return 104
)
for upgrade_mode in identical changed disabled denied mv-denied reload-failed load-mismatch pending-reload caller-home unowned-home; do
  run upgrade_agent_sudo_fixture "$upgrade_mode"
  expect "agent upgrade narrow sudo contract: $upgrade_mode" 0 is_silent
done

# Proxy variables are assigned dynamically by the extracted loader.
# shellcheck disable=SC2153,SC2154
upgrade_agent_proxy_fixture() (
  set -Eeuo pipefail
  local fixture="$TMP/upgrade-proxy" parser original_path
  mkdir -p "$fixture/bin"
  parser="$fixture/parser.sh"
  sed -n '/^load_agent_proxy_env() {$/,/^}$/p' "$UPGRADE_AGENT" >"$parser"
  [[ -s "$parser" ]] || return 1
  # This sources only the function extracted from repository code, never data.
  # shellcheck disable=SC1090
  source "$parser"
  cat >"$fixture/environment" <<EOF
# ignored comment
  http_proxy = 'http://file.example:8080' # ignored trailing comment
HTTPS_PROXY="http://file.example:8443"
NO_PROXY=localhost,127.0.0.1 # ignored trailing comment
PATH=/untrusted
FOO=untrusted
HTTP_PROXY=\$(touch $fixture/injected-file)
EOF
  cat >"$fixture/bin/systemctl" <<'EOF'
#!/usr/bin/env bash
[[ "$*" == 'show -p Environment --value clawctl-agent.service' ]] || exit 90
if [[ -f "$PROXY_FIXTURE/service" ]]; then cat "$PROXY_FIXTURE/service"; else exit 1; fi
EOF
  chmod +x "$fixture/bin/systemctl"
  export PROXY_FIXTURE="$fixture" PATH="$fixture/bin:$PATH"
  original_path=$PATH
  unset FOO http_proxy https_proxy HTTP_PROXY HTTPS_PROXY NO_PROXY ALL_PROXY
  export no_proxy=existing all_proxy=existing-all
  load_agent_proxy_env "$fixture/environment"
  [[ "$http_proxy" == http://file.example:8080 && "$HTTPS_PROXY" == http://file.example:8443 ]] || return 1
  [[ "$NO_PROXY" == localhost,127.0.0.1 && "$no_proxy" == existing && "$all_proxy" == existing-all ]] || return 1
  [[ "$HTTP_PROXY" == "\$(touch $fixture/injected-file)" && ! -e "$fixture/injected-file" ]] || return 1
  [[ "$PATH" == "$original_path" && ! ${FOO+x} ]] || return 1
  cat >"$fixture/service" <<EOF
"http_proxy=http://service.example:8080" HTTPS_PROXY="http://service.example:8443" 'NO_PROXY=localhost, service.example' https_proxy=http://service.example:443 ALL_PROXY=http://all.example:1080 PATH=/untrusted FOO=untrusted "HTTP_PROXY=\$(touch $fixture/injected-service)" "no_proxy=escaped\ space"
EOF
  load_agent_proxy_env "$fixture/environment"
  [[ "$http_proxy" == http://service.example:8080 && "$HTTPS_PROXY" == http://service.example:8443 ]] || return 1
  [[ "$NO_PROXY" == 'localhost, service.example' && "$no_proxy" == 'escaped space' ]] || return 1
  [[ "$https_proxy" == http://service.example:443 && "$ALL_PROXY" == http://all.example:1080 ]] || return 1
  [[ "$HTTP_PROXY" == "\$(touch $fixture/injected-service)" && ! -e "$fixture/injected-service" ]] || return 1
  [[ ! -e "$fixture/injected-file" && "$PATH" == "$original_path" && ! ${FOO+x} ]] || return 1
  rm "$fixture/service"
  load_agent_proxy_env "$fixture/missing"
  [[ "$http_proxy" == http://service.example:8080 && "$all_proxy" == existing-all ]] || return 1
)

run upgrade_agent_proxy_fixture
expect 'agent upgrade safely imports only proxies with service precedence and preserves missing values' 0 is_silent

run appears_in_order3 'sudo -n systemctl restart clawctl-agent.service' 'load_agent_proxy_env' '"$system_bin" verify --since "$started_at" --timeout 2m' "$UPGRADE_AGENT"
expect 'agent upgrade loads proxies after restart and before readiness verification' 0 is_silent

run appears_in_order3 'got="$(timeout 5 "$bin.new" version' 'sudo -n mv -f "$system_unit.new" "$system_unit"' 'sudo -n systemctl restart clawctl-agent.service' "$UPGRADE_AGENT"
expect 'agent upgrade validates binary before publishing unit and restarting' 0 is_silent

run appears_before 'Managed agent preflight failed: $target' 'scp -q -o BatchMode=yes "$source"' "$UPGRADE_AGENT"
expect 'agent upgrade validates the enrolled service account before transfer' 0 is_silent

run grep -Fq 'writable_roots="$(systemctl show clawctl-agent.service -p ReadWritePaths --value)"' "$UPGRADE_AGENT"
expect 'agent upgrade verifies the live writable-root contract' 0 is_silent

# systemd reports ReadWritePaths as the rendered unit writes them. Render the
# agent unit's line for a symlinked home with the upgrade's own resolver.
upgrade_agent_writable_roots_fixture() (
	local fixture HOME expected_roots='' reported
	fixture=$(mktemp -d "$TMP/writable-roots.XXXXXX")
	mkdir -p "$fixture/data/agent"
	ln -s "$fixture/data/agent" "$fixture/home"
	HOME=$fixture/home
	sed -n '/^resolve_unit_rw_paths() {/,/^}/p' "$UPGRADE_AGENT" >"$fixture/rw.sh"
	grep '^ReadWritePaths=' "$AGENT_UNIT" | sed "s|@@CLAWCTL_AGENT_HOME@@|$HOME|g" >"$fixture/unit"
	bash -c 'set -euo pipefail; source "$1"; resolve_unit_rw_paths "$2"' _ "$fixture/rw.sh" "$fixture/unit" || return 21
	reported=$(sed -n 's/^ReadWritePaths=//p' "$fixture/unit")
	eval "$(grep -x 'expected_roots=.*' "$UPGRADE_AGENT")"
	[[ -n "$expected_roots" && "$reported" == "$expected_roots" && "$reported" != "$HOME" ]]
)
run upgrade_agent_writable_roots_fixture
expect 'agent upgrade expects the writable roots systemd reports for the agent unit' 0 is_silent

run appears_in_order3 'sudo -n systemctl reset-failed clawctl-agent.service' 'sudo -n systemctl restart clawctl-agent.service' '"$system_bin" verify --since "$started_at" --timeout 2m' "$UPGRADE_AGENT"
expect 'agent upgrade requires a fresh Hub readiness receipt' 0 is_silent

run appears_in_order3 'sudo -n systemctl daemon-reload' 'systemctl --user disable --now clawctl-agent.service' 'sudo -n systemctl restart clawctl-agent.service' "$UPGRADE_AGENT"
expect 'agent upgrade migrates from the user manager without overlapping agents' 0 is_silent

run appears_before '[[ "$restarts" == "0" ]]' 'echo "Managed: agent=$running_version service=active jobs=enabled processes=1 restarts=0"' "$UPGRADE_AGENT"
expect 'agent upgrade publishes success only after the zero-restart gate' 0 is_silent

run grep -E '⚠|temporary|暫時|disclaimer|可能缺少|可能需要' "$UPGRADE_AGENT"
expect 'agent upgrade contains no defensive or temporary interface copy' 1 is_silent

run appears_before 'ensure_private_owned_directory "$CONFIG_DIR"' 'systemctl --user enable --now clawctl-hub.service' "$INSTALL_HUB"
expect 'clean install creates private config and writer-lock parents before Hub starts' 0 is_silent

run awk '
	/# --- 5\. / { in_directories=1; next }
	/# --- 6\. / { in_directories=0 }
	in_directories && /reject_unsafe_existing_directory "\$CONFIG_DIR"/ && !config_guard { config_guard=NR }
	in_directories && /reject_unsafe_existing_directory "\$STATE_DIR"/ && !state_guard { state_guard=NR }
	in_directories && /ensure_(owned|private|operator)_/ && !first_write { first_write=NR }
	END { exit !(config_guard > 0 && state_guard > 0 && first_write > config_guard && first_write > state_guard) }
' "$INSTALL_HUB"
expect 'installer rejects existing config/state targets before its first directory create or chmod' 0 is_silent

run grep -F 'mkdir -p "$BIN_DIR"' "$INSTALL_HUB"
expect 'installer never follows HOME-relative ancestors with recursive mkdir' 1 is_silent

run install_private_directory_fixture symlink
expect 'installer directory guard rejects a final symlink without chmodding its target' 1 has 'symlink'

run install_private_directory_fixture file
expect 'installer directory guard rejects a non-directory without changing its bytes or mode' 1 has 'directory'

run install_private_directory_fixture owned-directory
expect 'installer directory guard converges an owned canonical directory to 0700' 0 is_silent

run function_body_has reject_unsafe_existing_directory '! -O "$path"' "$INSTALL_HUB"
expect 'installer directory guard explicitly rejects a directory not owned by the caller' 0 is_silent

run install_ancestor_symlink_fixture config
expect 'installer rejects a symlinked HOME config ancestor before creating children through it' 1 has 'symlink'

run install_ancestor_symlink_fixture local
expect 'installer rejects a symlinked HOME local ancestor before creating children through it' 1 has 'symlink'

untrusted_install_home="$TMP/install-caller-controlled-home"
mkdir -p "$untrusted_install_home"
run env HOME="$untrusted_install_home" XDG_CONFIG_HOME="$untrusted_install_home/xdg" \
	bash "$INSTALL_HUB" --listen 100.64.0.1:8787 --operator-capability-prefix example.test/cap/clawctl
expect 'installer rejects caller-controlled HOME before resolving installation paths' 1 has_both 'canonical home' 'no installation paths created or modified'
run file_absent "$untrusted_install_home/.local"
expect 'installer HOME rejection creates no local lifecycle tree' 0 is_silent
run file_absent "$untrusted_install_home/xdg"
expect 'installer HOME rejection creates no XDG operator tree' 0 is_silent

for operator_script in "$INSTALL_HUB" "$UPGRADE_HUB"; do
	operator_name="$(basename "$operator_script")"
	run operator_config_resolution_fixture "$operator_script" default
	expect "$operator_name defaults operator discovery to HOME/.config" 0 has "file=$TMP/operator-config-resolution-$operator_name-default/home/.config/clawctl/operator.json"

	run operator_config_resolution_fixture "$operator_script" custom
	expect "$operator_name honors absolute canonical XDG_CONFIG_HOME" 0 has "file=$TMP/operator-config-resolution-$operator_name-custom/xdg/clawctl/operator.json"

	run operator_config_resolution_fixture "$operator_script" relative
	expect "$operator_name rejects relative XDG_CONFIG_HOME" 1 has 'canonical absolute'

	run operator_config_resolution_fixture "$operator_script" noncanonical
	expect "$operator_name rejects lexically non-canonical XDG_CONFIG_HOME" 1 has 'canonical absolute'

	run operator_config_resolution_fixture "$operator_script" symlink-root
	expect "$operator_name rejects a symlinked XDG_CONFIG_HOME" 1 has 'canonical absolute'

	run operator_config_directory_fixture "$operator_script" create
	expect "$operator_name safely creates a private custom XDG clawctl directory" 0 is_silent

	run operator_config_directory_fixture "$operator_script" symlink-final
	expect "$operator_name rejects a final XDG clawctl symlink without chmodding its target" 1 has 'symlink'

	run operator_config_directory_fixture "$operator_script" writable-root
	expect "$operator_name rejects a group-writable XDG config root before creating clawctl" 1 has 'group/other'
done

run appears_in_order3 'if [[ "$operator_ok" -ne 1 ]]' 'OPERATOR_TMP="$(mktemp' 'CLI operator discovery' "$INSTALL_HUB"
expect 'installer writes discovery only after the authenticated operator probe' 0 is_silent

run grep -F 'mv -fT -- "$OPERATOR_TMP" "$OPERATOR_CONFIG"' "$INSTALL_HUB"
expect 'installer atomically replaces the exact operator config path' 0 has 'mv -fT'

run appears_in_order3 'run_operator_auth_preflight "$BIN.new"' 'write_operator_discovery' 'stop_hub_for_database_move || exit 1' "$UPGRADE_HUB"
expect 'upgrade pins discovered authority after grant proof and before stopping Hub' 0 is_silent

run appears_in_order3 'make hub agent-bundles agent-bundles-darwin agent-bundles-windows VERSION="$VERSION"' './ops/publish-agent-bundles.sh --version "$VERSION"' 'stop_hub_for_database_move || exit 1' "$UPGRADE_HUB"
expect 'Hub upgrade publishes matching Agent bundles before stopping the live Hub' 0 is_silent

run appears_before '"$HERE/publish-agent-bundles.sh" --version "$BUNDLE_VERSION"' 'systemctl --user enable --now clawctl-hub.service' "$INSTALL_HUB"
expect 'Hub install publishes matching Agent bundles before starting the service' 0 is_silent

run grep -Fq "'ops/publish-agent-bundles.sh'" "$UPGRADE_HUB"
expect 'Hub dirty-version calculation includes the bundle publisher' 0 is_silent

run grep -Fq "'ops/agent-bundle-layout.txt'" "$UPGRADE_HUB"
expect 'Hub dirty-version calculation includes the bundle layout' 0 is_silent

run bash -n "$STAGE_HUB_UNIT"
expect 'stage-hub-unit shell syntax valid' 0 is_silent

run bash -n "$SAFE_UPGRADE_LOCK"
expect 'shared lifecycle lock shell syntax valid' 0 is_silent

run safe_upgrade_lock_fixture symlink
expect 'lifecycle lock rejects a symlink without truncating or chmodding its target' 1 has 'symlink/hardlink'

run safe_upgrade_lock_fixture hardlink
expect 'lifecycle lock rejects a hardlink without changing its shared inode' 1 has 'symlink/hardlink'

run safe_upgrade_lock_fixture parent-symlink
expect 'lifecycle lock rejects a non-canonical symlink parent before creating a lock' 1 has 'canonical non-symlink'

run safe_upgrade_lock_fixture existing
expect 'lifecycle lock preserves existing bytes while making the verified inode private' 0 is_silent

run safe_upgrade_lock_fixture group-writable-parent
expect 'owned group-writable legacy state directory converges to 0700 before lifecycle locking' 0 is_silent

run safe_upgrade_lock_fixture group-readable-parent
expect 'owned group-readable legacy state directory converges to 0700 before Go writer locking' 0 is_silent

run writer_lock_contention_fixture
expect 'shell writer lock fails closed when another ledger writer owns the inode' 0 is_silent

run grep -E 'systemctl --user (start|stop|restart|try-restart)' "$STAGE_HUB_UNIT"
expect 'unit staging has no code path that starts, stops or restarts Hub' 1 is_silent

run grep -F 'systemctl --user daemon-reload' "$STAGE_HUB_UNIT"
expect 'unit staging asks upstream systemd to reload the atomic file' 0 has 'daemon-reload'

run grep -F '"${LOADED[MainPID]}" != "$before_pid"' "$STAGE_HUB_UNIT"
expect 'unit staging rejects any live PID change' 0 has 'before_pid'

run grep -F 'git show "$revision:ops/clawctl-hub.service"' "$STAGE_HUB_UNIT"
expect 'unit staging refuses to overwrite files outside tracked unit history' 0 has 'git show'

run stage_checked_in_unit_fixture success
expect 'unit staging atomically reloads an exact contract without changing process identity' 0 has 'no restart'

run stage_checked_in_unit_fixture worktree-drift
expect 'unit staging reads the captured content-addressed HEAD blob after verification' 0 has 'no restart'
run cmp -s -- "$TMP/stage-function-worktree-drift/committed" "$TMP/stage-function-worktree-drift/unit"
expect 'a worktree TOCTOU change cannot become the staged unit bytes' 0 is_silent

run stage_checked_in_unit_fixture reload-fail
expect 'daemon-reload failure reports a monotonic rerun path and returns non-zero' 1 has_both 'left on disk' 'Rerun'
run cmp -s -- "$TMP/stage-function-reload-fail/desired" "$TMP/stage-function-reload-fail/unit"
expect 'daemon-reload failure leaves the desired unit on disk instead of rolling backward' 0 is_silent

run stage_checked_in_unit_fixture fail-rerun
expect 'rerunning after daemon-reload failure converges without a service restart' 0 has_both 'Rerun' 'no restart'

run stage_checked_in_unit_fixture interrupt
expect 'interruption immediately after atomic mv exits with the signal status' 143 is_silent
run cmp -s -- "$TMP/stage-function-interrupt/desired" "$TMP/stage-function-interrupt/unit"
expect 'post-mv interruption keeps the desired unit as the monotonic recovery point' 0 is_silent
run file_absent "$TMP/stage-function-interrupt/systemctl.log"
expect 'post-mv interruption cannot claim or attempt daemon-reload' 0 is_silent

run stage_checked_in_unit_fixture invocation-drift
expect 'unit staging rejects a changed systemd InvocationID even if PID and counter match' 1 has 'loaded contract'

run stage_checked_in_unit_fixture restart-invalid
expect 'unit staging rejects a non-numeric NRestarts property' 1 has 'loaded contract'

run stage_checked_in_unit_fixture pid-drift
expect 'unit staging rejects a changed MainPID after daemon-reload' 1 has 'loaded contract'

run stage_repo_guard_fixture dirty-assume-unchanged
expect 'HEAD blob comparison catches dirty unit hidden by assume-unchanged' 1 is_silent

run stage_repo_guard_fixture dirty-skip-worktree
expect 'HEAD blob comparison catches dirty unit hidden by skip-worktree' 1 is_silent

run stage_repo_guard_fixture managed-history
expect 'unit staging recognizes an installed byte-exact historical repo revision' 0 is_silent

run stage_repo_guard_fixture unmanaged
expect 'unit staging rejects an installed unit absent from repo history' 1 is_silent

good_metrics='clawctl_build_info{version="new-version"} 1'
run verify_fixture 200 "$good_metrics" 0
expect 'all six Hub verification gates accept an exact healthy candidate' 0 is_silent

run verify_fixture 200 "$good_metrics" 0 200 alive 200 '<html></html>' 1 0 clawctl-hub 0
expect 'candidate without a process-lifetime writer lock cannot pass verification' 1 has 'does not hold'

run verify_fixture 200 "$good_metrics" 1 200 alive 200 '<html></html>' 1 0 clawctl-hub 0
expect 'legacy rollback explicitly discloses its relaxed writer-lock gate' 0 has 'legacy recovery'

run verify_fixture 500 "$good_metrics" 0
expect 'metrics HTTP 500 cannot pass with a forged correct build_info body' 1 has 'HTTP 500'

run verify_fixture 404 '' 0
expect 'candidate metrics 404 is a hard failure' 1 has 'version evidence'

run verify_fixture 404 '' 1
expect 'explicit legacy verification may disclose and tolerate metrics 404' 0 has 'This version has no /metrics'

duplicate_metrics="$good_metrics
$good_metrics"
run verify_fixture 200 "$duplicate_metrics" 0
expect 'duplicate build_info samples fail the unique version evidence gate' 1 has 'count=2'

run verify_fixture 200 "$good_metrics" 0 500 alive
expect 'healthz HTTP 500 cannot pass with body alive' 1 has 'healthz'

run verify_fixture 200 "$good_metrics" 0 200 alive 500 '<html></html>'
expect 'homepage HTTP 500 cannot pass with a complete-looking body' 1 has 'Homepage'

run verify_fixture 200 "$good_metrics" 0 200 alive 200 '<html></html>' 0
expect 'a manually started Hub cannot pass while the systemd unit is inactive' 1 has 'systemd'

run verify_fixture 200 "$good_metrics" 0 200 alive 200 '<html></html>' 1 0 $'clawctl-hub\nclawctl-hub.pre'
expect 'verification counts renamed Hub binaries as a second process' 1 has '2 clawctl-hub'

run drain_fixture 'clawctl-hub.pre'
expect 'database drain rejects a renamed Hub binary' 1 has 'not cleanly stopped'

run grep -F 'check_rollback_compatibility "$PREV_PROBE"' "$UPGRADE_HUB"
expect 'manual rollback requires previous binary capability through a private probe' 0 has 'check_rollback_compatibility'

run appears_in_order3 'check_rollback_compatibility "$BIN" "current version $current"' 'check_rollback_compatibility "$PREV_PROBE" "previous version $prev"' 'begin_upgrade_maintenance "$BIN"' "$UPGRADE_HUB"
expect 'manual rollback checks forward-only work with current binary before consulting previous binary' 0 is_silent

run grep -F 'restore_binary_after_snapshot_failure "$BIN.failed" "$current" "$rollback_snapshot"' "$UPGRADE_HUB"
expect 'manual rollback snapshot failure enters the fail-closed restore path' 0 has 'restore_binary_after_snapshot_failure'

run grep -F 'restore_binary_after_snapshot_failure "$BIN.prev" "$was" "$PREUPGRADE_DB_BACKUP"' "$UPGRADE_HUB"
expect 'upgrade snapshot failure enters the fail-closed restore path' 0 has 'restore_binary_after_snapshot_failure'

run function_body_lacks restore_binary_after_snapshot_failure remove_upgrade_maintenance_marker "$UPGRADE_HUB"
expect 'snapshot failure path cannot remove the maintenance marker' 0 is_silent

run function_body_lacks restore_binary_after_snapshot_failure restart_current_after_refusal "$UPGRADE_HUB"
expect 'snapshot failure path cannot restart the Hub' 0 is_silent

run function_body_has restore_binary_after_snapshot_failure 'DB/WAL/SHM' "$UPGRADE_HUB"
expect 'snapshot failure gives explicit DB and sidecar recovery guidance' 0 is_silent

run function_body_has stage_executable_probe 'install -m 0600 -- "$source" "$probe"' "$UPGRADE_HUB"
expect 'binary recovery stages a private verified executable' 0 is_silent

run function_body_has stage_executable_probe 'rm -- "$probe"' "$UPGRADE_HUB"
expect 'private binary probes unlink their pathname before becoming executable' 0 is_silent

run private_probe_fixture
expect 'an unlinked fd-backed private binary probe executes and disappears on cleanup' 0 is_silent

run grep -F 'mv -fT -- "$restore_tmp" "$BIN"' "$UPGRADE_HUB"
expect 'binary recovery replaces the installed path atomically only after staging' 0 has 'restore_tmp'

run grep -F 'installed version' "$UPGRADE_HUB"
expect 'binary recovery rechecks the installed executable before marker removal' 0 has 'installed version'

run binary_restore_fixture install-failure
expect 'binary install failure leaves the installed path unchanged and fails closed' 0 has 'install'

run binary_restore_fixture missing
expect 'missing saved binary leaves the installed path unchanged and fails closed' 0 has 'cannot find'

run grep -F 'cp "$BIN.prev" "$BIN"' "$UPGRADE_HUB"
expect 'automatic rollback cannot silently continue after an unchecked binary copy' 1 is_silent

run grep -F 'fail_closed_binary_restore "automatic rollback cannot find $BIN.prev' "$UPGRADE_HUB"
expect 'automatic rollback missing previous binary is explicitly fail closed' 0 has 'fail_closed_binary_restore'

run grep -F 'restore_binary_after_handoff_refusal "$BIN.failed" "$current"' "$UPGRADE_HUB"
expect 'post-snapshot legacy capability refusal may use the recoverable handoff path' 0 has 'restore_binary_after_handoff_refusal'

run grep -F 'verify "$VERSION" 0' "$UPGRADE_HUB"
expect 'candidate verification requires metrics evidence' 0 has 'verify "$VERSION" 0'

run grep -F -- '--operator-auth-check' "$UPGRADE_HUB"
expect 'upgrade invokes the candidate-owned LocalAPI grant preflight' 0 has '--operator-auth-check'

run appears_in_order3 'if run_operator_auth_preflight "$BIN.new"; then' 'echo "→ Stopping Hub"' 'create_rollback_snapshot "$CANDIDATE_PROBE"' "$UPGRADE_HUB"
expect 'operator grant preflight runs before Hub stop and database snapshot' 0 is_silent

run operator_auth_preflight_fixture success
expect 'systemd-owned grant preflight accepts one exact v1 self-only sentinel' 0 has_both 'resolved-listen=100.64.200.2:8787' 'resolved-url=http://100.64.200.2:8787'

run grep -Fx -- '--operator-auth-check' "$TMP/operator-auth-preflight/args-success"
expect 'candidate preflight receives only its mode flag, not shell-parsed auth values' 0 has '--operator-auth-check'

run grep -F -- "EnvironmentFile=-$TMP/hub env must stay opaque" "$TMP/operator-auth-preflight/args-success"
expect 'transient preflight delegates the exact opaque EnvironmentFile path to systemd' 0 has 'EnvironmentFile='

for preflight_guard in --collect TimeoutStartSec=5s RuntimeMaxSec=10s TimeoutStopSec=2s KillMode=control-group SendSIGKILL=yes NoNewPrivileges=yes ProtectSystem=strict ProtectHome=read-only PrivateTmp=yes RestrictSUIDSGID=yes LockPersonality=yes; do
	run grep -Fx -- "$preflight_guard" "$TMP/operator-auth-preflight/args-success"
	expect "transient preflight pins $preflight_guard" 0 has "$preflight_guard"
done

run grep -Fx -- '--listen' "$TMP/operator-auth-preflight/args-success"
expect 'preflight never passes a shell-parsed listener flag' 1 is_silent

run grep -Fx -- '--operator-capability-prefix' "$TMP/operator-auth-preflight/args-success"
expect 'preflight never passes a shell-parsed capability flag' 1 is_silent

run operator_auth_preflight_fixture deny
expect 'candidate denial keeps its non-zero status through the set-e-safe capture path' 42 has_both 'exit 42' 'OPERATOR_CAPABILITY_REQUIRED'

run operator_auth_preflight_fixture empty
expect 'exit zero without the versioned sentinel fails closed' 1 has 'preflight failed'

run operator_auth_preflight_fixture wrong-version
expect 'an unknown sentinel version fails closed' 1 has 'preflight failed'

run operator_auth_preflight_fixture different-source
expect 'a successful probe for anything except the Hub self-source fails closed' 1 has 'preflight failed'

run operator_auth_preflight_fixture multiline
expect 'extra candidate output cannot be mistaken for the single success sentinel' 1 has 'preflight failed'

run operator_auth_preflight_fixture hang
expect 'a wedged transient manager/client path is bounded and fails closed' 124 has 'exit 124'

run operator_auth_failure_handoff_fixture
expect 'preflight denial exits before the exact rollout segment can stop Hub' 42 has 'Preflight'
run file_absent "$TMP/operator-auth-handoff/clawctl-hub.new"
expect 'preflight denial removes only the unactivated candidate' 0 is_silent
run file_absent "$TMP/operator-auth-handoff/stop-called"
expect 'preflight denial leaves the live systemd unit untouched' 0 is_silent

run systemd_unit_contract_fixture good
expect 'exact installed systemd execution and environment contract is accepted' 0 is_silent
for contract_mode in read-fail not-loaded wrong-fragment dropin wrong-envfile missing-default unset pam wrong-exec wrong-db need-reload disk-drift; do
	run systemd_unit_contract_fixture "$contract_mode"
	expect "systemd contract rejects $contract_mode drift before rollout" 1 has '✗'
done

run appears_before 'if [[ $ROLLBACK -eq 1 ]]; then' 'if ! verify_systemd_unit_contract; then' "$UPGRADE_HUB"
expect 'emergency rollback is not gated by forward-only systemd auth settings' 0 is_silent

run grep -E 'verify "\$(current|prev|was)" 1' "$UPGRADE_HUB"
expect 'legacy recovery verification explicitly opts into old metrics compatibility' 0 has ' 1'

run grep -F -- '--rollback-snapshot --maintenance-already-held --db "$DB" --out "$destination"' "$UPGRADE_HUB"
expect 'candidate uses SQLite online rollback snapshot under a verified existing marker' 0 has '--maintenance-already-held'

run appears_in_order3 'begin_upgrade_maintenance "$BIN.new"' 'move_installed_binary_to_dormant "$BIN.prev"' 'if ! assert_no_hub_process; then' "$UPGRADE_HUB"
expect 'maintenance precedes disabling the old binary and the final process drain' 0 is_silent

run appears_before 'if ! assert_no_hub_process; then' 'create_rollback_snapshot "$CANDIDATE_PROBE"' "$UPGRADE_HUB"
expect 'snapshot starts only after dormant-binary process drain' 0 is_silent

run function_body_has move_installed_binary_to_dormant 'make_dormant_binary_non_executable "$BIN"' "$UPGRADE_HUB"
expect 'installed binary is non-executable before it receives a dormant suffix' 0 is_silent

run function_body_has stage_executable_probe 'chmod 0700 -- "/proc/$owner_pid/fd/$probe_fd"' "$UPGRADE_HUB"
expect 'dormant compatibility checks use a private executable probe' 0 is_silent

run grep -F 'upgrade-protocol-ready:v1 stopped-check=true ledger-path=true maintenance-self-disable=true held-snapshot=true dormant-artifacts=true writer-lock-gate=true' "$UPGRADE_HUB"
expect 'upgrade requires the complete versioned fail-closed protocol sentinel' 0 has 'upgrade-protocol-ready:v1'

run grep -F 'timeout 5 "$BIN.prev"' "$UPGRADE_HUB"
expect 'upgrade script never directly executes dormant .prev' 1 is_silent

run grep -F 'create_rollback_snapshot "$BIN.failed"' "$UPGRADE_HUB"
expect 'upgrade script never directly executes dormant .failed for snapshots' 1 is_silent

run awk '
	/acquire_database_writer_lock \|\| exit 1/ { acquisitions++ }
	END { exit !(acquisitions == 3) }
' "$UPGRADE_HUB"
expect 'manual rollback, forward rollout and automatic rollback each acquire the writer lock after stop' 0 is_silent

run appears_in_order3 'stop_hub_for_database_move || exit 1' 'acquire_database_writer_lock || exit 1' 'verify_stopped_hub_contract "$BIN"' "$UPGRADE_HUB"
expect 'manual rollback proves the exact stopped unit and recursive cgroup after taking locks' 0 is_silent

run appears_in_order3 'acquire_database_writer_lock || exit 1' 'verify_stopped_hub_contract "$BIN"' 'check_rollback_compatibility "$PREV_PROBE"' "$UPGRADE_HUB"
expect 'manual rollback owns both locks and proves stopped state before its first DB read' 0 is_silent

run appears_in_order3 'echo "→ Stopping Hub"' 'acquire_database_writer_lock || exit 1' 'check_rollback_compatibility "$BIN.new"' "$UPGRADE_HUB"
expect 'forward rollout owns the writer lock before compatibility and snapshot reads' 0 is_silent

run appears_in_order3 'acquire_database_writer_lock || exit 1' 'verify_stopped_hub_contract "$BIN.new"' 'check_rollback_compatibility "$BIN.new"' "$UPGRADE_HUB"
expect 'forward rollout re-proves exact stopped state immediately before its first DB read' 0 is_silent

run appears_before 'create_rollback_snapshot "$CANDIDATE_PROBE"' 'mv -fT -- "$BIN.new" "$BIN"' "$UPGRADE_HUB"
expect 'verified snapshot exists before candidate occupies installed path' 0 is_silent

run appears_in_order3 'mv -fT -- "$BIN.new" "$BIN"' 'release_writer_lock' 'systemctl --user start "$UNIT"' "$UPGRADE_HUB"
expect 'forward rollout releases the shell writer lock immediately before candidate start' 0 is_silent

run grep -F 'cp "$DB" ' "$UPGRADE_HUB"
expect 'upgrade never raw-copies live SQLite main file' 1 is_silent

run grep -F 'PREUPGRADE_WAL_' "$UPGRADE_HUB"
expect 'rollback coordinate is standalone and has no separately timed WAL' 1 is_silent

run grep -F 'chmod 0700 "$quarantine"' "$UPGRADE_HUB"
expect 'failed migrated DB quarantine is explicitly private' 0 has '0700'

run grep -F 'mv -- "$candidate" "$quarantine/"' "$UPGRADE_HUB"
expect 'failed DB plus WAL/SHM are moved into quarantine' 0 has 'quarantine'

run function_body_has quarantine_failed_database 'durably_sync_path "$(dirname "$DB")"' "$UPGRADE_HUB"
expect 'failed DB quarantine is durable in the live ledger directory' 0 is_silent

run grep -F "for suffix in '' '-wal' '-shm' '-journal'; do" "$UPGRADE_HUB"
expect 'failed candidate rollback journal is quarantined with its database' 0 has "'-journal'"

run grep -F 'rm -f -- "$DB-wal" "$DB-shm" "$DB-journal"' "$UPGRADE_HUB"
expect 'database restore removes every incompatible SQLite sidecar' 0 has 'DB-journal'

run function_body_has restore_preupgrade_database 'durably_sync_path "$DB"' "$UPGRADE_HUB"
expect 'restored pre-upgrade database is synced before legacy binary publication' 0 is_silent

run function_body_has restore_preupgrade_database 'durably_sync_path "$(dirname "$DB")"' "$UPGRADE_HUB"
expect 'restored or absent database directory entry is synced before legacy handoff' 0 is_silent

run appears_before 'quarantine_failed_database "$quarantine"' 'restore_preupgrade_database "$PREUPGRADE_DB_BACKUP"' "$UPGRADE_HUB"
expect 'automatic rollback quarantines migrated DB before restoring backup' 0 is_silent

run awk '
	/automatic rollback failed to isolate failed candidate/ { in_auto=1 }
	in_auto && /quarantine_failed_database "\$quarantine"/ { quarantine=NR }
	in_auto && /restore_preupgrade_database "\$PREUPGRADE_DB_BACKUP"/ { restore=NR }
	END { exit !(in_auto && quarantine > 0 && restore > quarantine) }
' "$UPGRADE_HUB"
expect 'automatic rollback isolates the candidate before quarantine and database restore' 0 is_silent

run appears_before_last 'restore_preupgrade_database "$PREUPGRADE_DB_BACKUP"' 'systemctl --user start "$UNIT"' "$UPGRADE_HUB"
expect 'automatic rollback restores pre-upgrade DB before old Hub starts' 0 is_silent

run appears_in_order3 'if verify "$VERSION" 0; then' 'remove_upgrade_maintenance_marker' 'exit 0' "$UPGRADE_HUB"
expect 'successful candidate is verified before maintenance writes reopen' 0 is_silent

run appears_in_order3 'if verify "$VERSION" 0; then' 'durably_sync_path "$(dirname "$DB")" "verified candidate ledger state"' 'remove_upgrade_maintenance_marker' "$UPGRADE_HUB"
expect 'verified candidate ledger is durable before maintenance writes reopen' 0 is_silent

run appears_in_order3 'restore_preupgrade_database "$PREUPGRADE_DB_BACKUP"' 'systemctl --user start "$UNIT"' 'durably_sync_path "$(dirname "$DB")" "verified automatic rollback ledger state"' "$UPGRADE_HUB"
expect 'automatic rollback keeps maintenance across restored Hub start and verification' 0 is_silent

run appears_in_order3 'durably_sync_path "$(dirname "$DB")" "verified automatic rollback ledger state"' 'remove_upgrade_maintenance_marker' 'Already rolled back to $was' "$UPGRADE_HUB"
expect 'automatic rollback reopens writes only after restored Hub verification' 0 is_silent

run appears_in_order3 'durably_sync_path "$BIN.new" "staged candidate binary"' 'mv -fT -- "$BIN.new" "$BIN"' 'systemctl --user start "$UNIT"' "$UPGRADE_HUB"
expect 'candidate bytes are durable before activation and service start' 0 is_silent

run appears_before 'for dormant in "${stale_binary_artifacts[@]}"; do' 'if ! verify_no_stale_maintenance_marker; then' "$UPGRADE_HUB"
expect 'interrupted binary artifacts are disabled before stale marker refusal' 0 is_silent

run grep -F 'make_dormant_binary_non_executable "$BIN.new" "unactivated candidate binary"' "$UPGRADE_HUB"
expect 'every pre-activation exit makes a staged candidate non-executable' 0 has 'BIN.new'

run function_body_appears_in_order3 fail_closed_started_recovery 'make_dormant_binary_non_executable "$BIN"' 'systemctl --user stop "$UNIT"' 'if ! assert_no_hub_process; then' "$UPGRADE_HUB"
expect 'failed recovery verification disables, stops and drains the installed Hub' 0 is_silent

run function_body_appears_in_order3 restart_current_after_refusal 'if verify "$current" 1; then' 'durably_sync_path "$(dirname "$DB")"' 'remove_upgrade_maintenance_marker' "$UPGRADE_HUB"
expect 'restored current Hub keeps maintenance until post-start verification' 0 is_silent

run appears_in_order3 'if verify "$prev" 1; then' 'durably_sync_path "$(dirname "$DB")" "verified legacy rollback ledger state"' 'remove_upgrade_maintenance_marker' "$UPGRADE_HUB"
expect 'manual rollback keeps maintenance until legacy verification succeeds' 0 is_silent

run grep -E 'trap .*MAINTENANCE_MARKER|trap .*remove_upgrade_maintenance_marker' "$UPGRADE_HUB"
expect 'interruption cannot silently clear the maintenance marker' 1 is_silent

run awk '
	/if \[\[ "\$r" != "0" \]\]/ { in_restart_failure=1 }
	in_restart_failure && /ok=1/ { found=1 }
	END { exit !found }
' "$UPGRADE_HUB"
expect 'NRestarts nonzero is a failed verification gate, not a warning' 0 is_silent

run appears_in_order3 'mv -fT -- "$BIN.new" "$BIN"' 'systemctl --user reset-failed "$UNIT"' 'systemctl --user start "$UNIT"' "$UPGRADE_HUB"
expect 'restart counter is reset before candidate verification window' 0 is_silent

run grep -F '支援手動 --rollback' "$UPGRADE_HUB"
expect 'success handoff does not promise unsupported first-upgrade rollback' 1 is_silent

# Keep this contention fixture in the writable test tree, not the real Hub state.
lock_path="$TMP/upgrade-lock-state/clawctl.sqlite.upgrade.lock"
lock_upgrade="$TMP/upgrade-hub-lock-fixture.sh"
sed -e "s|^DB=.*|DB=\"$TMP/upgrade-lock-state/clawctl.sqlite\"|" -e "s|^cd .*|cd \"$ROOT\"|" "$UPGRADE_HUB" >"$lock_upgrade"
lock_ready="$TMP/upgrade-lock-ready"
lock_release="$TMP/upgrade-lock-release"
mkdir -p "$(dirname "$lock_path")"
(
	exec 8>"$lock_path"
	flock 8
	: >"$lock_ready"
	while [[ ! -e "$lock_release" ]]; do sleep 0.02; done
) &
lock_holder=$!
for _ in $(seq 1 100); do
	[[ -e "$lock_ready" ]] && break
	sleep 0.02
done
run bash "$lock_upgrade"
touch "$lock_release"
wait "$lock_holder"
expect 'a second upgrade process fails immediately on the lifecycle lock' 1 has_both 'Another' 'upgrade'

stale_marker="$TMP/clawctl.sqlite.upgrade-maintenance"
printf 'interrupted\n' >"$stale_marker"
stale_source="$(sed -n '/^verify_no_stale_maintenance_marker() {$/,/^}$/p' "$UPGRADE_HUB")"
run bash -c 'MAINTENANCE_MARKER=$1; eval "$2"; verify_no_stale_maintenance_marker' _ "$stale_marker" "$stale_source"
expect 'stale upgrade marker fails closed before build or DB handling' 1 has_both 'leftover' 'Next step'

untrusted_home="$TMP/caller-controlled-home"
systemctl_called="$TMP/systemctl-called"
home_guard_bin="$TMP/home-guard-bin"
mkdir -p "$untrusted_home" "$home_guard_bin"
printf '#!/usr/bin/env bash\n: >"$SYSTEMCTL_CALLED"\nexit 88\n' >"$home_guard_bin/systemctl"
chmod +x "$home_guard_bin/systemctl"
run env HOME="$untrusted_home" SYSTEMCTL_CALLED="$systemctl_called" \
	PATH="$home_guard_bin:/usr/bin:/bin" bash "$UPGRADE_HUB"
expect 'caller-controlled HOME is rejected before lifecycle paths are resolved' 1 has_both 'canonical home' 'no lock created'
run file_absent "$systemctl_called"
expect 'HOME rejection cannot reach systemctl' 0 is_silent
run file_absent "$untrusted_home/.local"
expect 'HOME rejection creates neither lock nor database directory under the fake home' 0 is_silent

stamp="$TMP/hub.stamp"
now=$(date -u +%s)

printf '%s\n' "$now" >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat "$DEADMAN" "$stamp"
expect 'fresh timestamp passes silently' 0 is_silent

printf '%s\n' "$((now - 25 * 3600))" >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat "$DEADMAN" "$stamp"
expect 'timestamp within threshold passes silently' 0 is_silent

printf '%s\n' "$((now - 30 * 3600))" >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat "$DEADMAN" "$stamp"
expect 'expired timestamp reports hours and threshold' 1 has_both '已經 30 小時' '上限 26'

printf '%s\n' "$((now + 7200))" >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat "$DEADMAN" "$stamp"
expect 'future timestamp is rejected' 1 has '未來'

rm -f "$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat "$DEADMAN" "$stamp"
expect 'missing timestamp is rejected' 1 has '找不到時間戳'

printf '%s\n' 'not-a-number' >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat "$DEADMAN" "$stamp"
expect 'non-numeric timestamp is rejected' 1 has '不是一個 unix 時間'

printf '%s\n' "$((now - 30 * 3600))" >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=false "$DEADMAN" "$stamp"
expect 'alert channel failure preserves original message' 1 has_both '已經 30 小時' 'alert channel failed'

run env -u DEADMAN_ALERT_CMD PATH="$TMP/bin:/usr/bin:/bin" "$DEADMAN" "$stamp"
expect 'unset alert command does not masquerade as channel failure' 1 lacks '回傳非零'

# --- 手動執行要在**訊息裡**說自己是手動的。
#
# ⚠⚠ 2026-09-03 02:24（EDT）operator 的手機連響四次，四則長得跟真的機隊全滅
# 一模一樣。那是我在 sampleagent2 上手動把六種情境跑過一遍，其中四種會叫。
# 他收到的前四則告警全是假的，而且**他分不出來**——
# 然後下一則真的來的時候，他會先問「是不是又在測」。
#
# ⚠ 標記必須在訊息本體裡：手機上看得到的只有訊息，看不到 stderr。
printf '%s\n' "$((now - 30 * 3600))" >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat \
	SSH_CONNECTION='10.0.0.1 22 10.0.0.2 22' "$DEADMAN" "$stamp"
expect 'manual alert execution tags manual source' 1 has_both '已經 30 小時' '來源：manual'

# ⚠⚠ 反面，而且這一條比上面那條重要：cron 的真告警**不准**被加上這句話。
# 一則真的半夜告警如果寫著「這是有人手動跑的」，人就不會去看機隊 ——
# 那比沒有標記更糟。cron 沒有 TTY、也沒有 SSH_*。
run env -i PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat "$DEADMAN" "$stamp" </dev/null
expect 'scheduled alert is not tagged as manual' 1 lacks '來源：manual'
expect 'scheduled alert itself is still delivered' 1 has '已經 30 小時'

run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat "$DEADMAN" --test
expect '--test sends test message successfully' 0 has 'clawctl deadman 測試'
expect '--test reports daily health check disabled' 0 has 'Daily health check: disabled'

run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat \
	DEADMAN_ALERT_CHECK_CMD=true "$DEADMAN" --test
expect '--test reports daily health check enabled' 0 has 'Daily health check: enabled'

# --- 平日健檢：早報正常，但告警管道自己壞了。
#
# ⚠⚠ 這是這支腳本最重要、也最容易被寫成靜音的一種狀態：**今天沒有壞消息**。
# 一個只在出事那天才會被用到的告警管道，等於一條沒有被測試的路徑 ——
# token 三個月前被撤銷也不會有人知道，直到它唯一該說話的那天（§5.23）。
printf '%s\n' "$now" >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat \
	DEADMAN_ALERT_CHECK_CMD=true "$DEADMAN" "$stamp"
expect 'passing health check stays silent' 0 is_silent

# ⚠ 時間戳是新鮮的 —— 舊的判斷邏輯到這裡會 exit 0 而且一個字都不印。
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat \
	DEADMAN_ALERT_CHECK_CMD=false "$DEADMAN" "$stamp"
expect 'healthy report but broken channel is not silent' 1 has '告警通道健檢失敗'
expect 'health check failure only reports current status' 1 lacks '下一次真的出事'
# ⚠ `false` 什麼都不印。沒有這一條的話訊息會是「壞了：」後面空一片，
# 收到的人會先去查訊息怎麼被截斷了，而不是去查管道。
expect 'health check with no output notes lack of message' 1 has '健檢沒有印任何訊息'

# ⚠ 健檢的輸出要帶進訊息裡，否則人只知道「壞了」不知道壞在哪。
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat \
	DEADMAN_ALERT_CHECK_CMD='echo token revoked; exit 1' "$DEADMAN" "$stamp"
expect 'includes health check reason in alert' 1 has 'token revoked'

# ⚠ 沒設健檢是選配，不是每天警告一次的理由。
run env -u DEADMAN_ALERT_CHECK_CMD PATH="$TMP/bin:/usr/bin:/bin" \
	DEADMAN_ALERT_CMD=cat "$DEADMAN" "$stamp"
expect 'unset health check does not warn daily' 0 is_silent

# ⚠⚠ 健檢**不准**擋住真告警。過期的時間戳才是這支腳本的主要工作；
# 一個「因為健檢先失敗所以沒講早報沒來」的死人之鐘是本末倒置。
printf '%s\n' "$((now - 30 * 3600))" >"$stamp"
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=cat \
	DEADMAN_ALERT_CHECK_CMD=false "$DEADMAN" "$stamp"
expect 'health check must not block real alert' 1 has '已經 30 小時'
printf '%s\n' "$now" >"$stamp"

# ⚠ 這兩個狀態的修法不同；只驗「非零」會把操作指引也一起弄丟。
run env PATH="$TMP/bin:/usr/bin:/bin" DEADMAN_ALERT_CMD=false "$DEADMAN" --test
expect '--test returns 1 on channel failure' 1 has 'Alert channel failed'

run env -u DEADMAN_ALERT_CMD PATH="$TMP/bin:/usr/bin:/bin" "$DEADMAN" --test
expect '--test returns 2 when not configured' 2 has 'Alert channel not configured'

# --- ops/prometheus/rules/*.yml：判斷搬到規則那一側之後，規則檔就是程式碼。
#
# ⚠ 一個 YAML 縮排錯掉的規則檔，Prometheus reload 會拒絕整份 —— 而「reload
# 失敗」在 systemctl 上只是一行 warning，舊規則繼續跑，畫面上什麼都不缺。
# 所以規則檔跟 Go 一樣要在 commit 之前被機器讀一次。
# promtool 在的時候規則檔必須過。本機沒裝時跳過，並把那件事講清楚。
# CI 設 CLAWCTL_REQUIRE_PROMTOOL=1 時，沒有 promtool 仍然是失敗。
if command -v promtool >/dev/null 2>&1; then
	run promtool check rules "$ROOT"/ops/prometheus/rules/*.yml
	expect 'promtool parses rules/*.yml' 0 has 'SUCCESS'
	expect 'no rules/*.yml file is broken' 0 lacks 'FAILED'
elif [ "${CLAWCTL_REQUIRE_PROMTOOL:-}" = "1" ]; then
	rc=127; output='promtool not in PATH'
	fail 'promtool parses rules/*.yml (CLAWCTL_REQUIRE_PROMTOOL=1, cannot pass without promtool)'
else
	echo "skip: promtool not in PATH, skipping ops/prometheus/rules/*.yml. Must fail in CI when CLAWCTL_REQUIRE_PROMTOOL=1."
fi

# Hub probe installer and alert rules.
run bash "$ROOT/ops/prometheus/test-install-hub-probe.sh"
expect 'Hub probe installer cases pass' 0 has 'failed: 0'
if command -v promtool >/dev/null 2>&1; then
	run promtool test rules "$ROOT/ops/prometheus/hub-probe/rules_test.yml"
	expect 'promtool tests Hub probe alerts' 0 has 'SUCCESS'
elif [ "${CLAWCTL_REQUIRE_PROMTOOL:-}" = "1" ]; then
	rc=127; output='promtool not in PATH'
	fail 'promtool tests Hub probe alerts (CLAWCTL_REQUIRE_PROMTOOL=1)'
else
	echo 'skip: promtool not in PATH, skipping Hub probe alert tests.'
fi

# --- ops/prometheus/install.sh only calls stage scripts that exist.
# It once called an install script that was never in this tree, so the first
# stage could not run at all.
missing=""
stages=0
for s in $(grep -o '"\$HERE/[^"]*\.sh"' "$ROOT/ops/prometheus/install.sh" | sed 's|"\$HERE/||; s|"$||'); do
	# listen.sh is sourced, mode 0644. It is not one of the stage scripts.
	if [ "$s" = "listen.sh" ]; then
		[ -f "$ROOT/ops/prometheus/$s" ] || missing="$missing $s"
		continue
	fi
	stages=$((stages + 1))
	[ -x "$ROOT/ops/prometheus/$s" ] || missing="$missing $s"
done
rc=0
output="stages=$stages missing:${missing:- none}"
if [ "$stages" -ge 3 ] && [ -z "$missing" ]; then
	pass 'ops/prometheus/install.sh calls only stage scripts that exist'
else
	fail 'ops/prometheus/install.sh calls only stage scripts that exist'
fi

# install-prometheus.sh 原樣安裝 prometheus.yml；alerting 只靠 install-alertmanager.sh
# 補上的話，單獨重跑第 1 段就會安靜地停掉告警投遞。
if grep -q '^alerting:' "$ROOT/ops/prometheus/prometheus.yml" &&
	grep -q 'targets: \["localhost:9093"\]' "$ROOT/ops/prometheus/prometheus.yml"; then
	pass 'ops/prometheus/prometheus.yml sends alerts to the Alertmanager of install-alertmanager.sh'
else
	fail 'ops/prometheus/prometheus.yml sends alerts to the Alertmanager of install-alertmanager.sh'
fi

# scrape_config_files needs Prometheus 2.43; Debian 12 ships 2.42 and Ubuntu 22.04 2.31.
# Only install-hub-probe.sh adds it, after it checks the version.
if grep -q 'scrape_config_files' "$ROOT/ops/prometheus/prometheus.yml"; then
	fail 'ops/prometheus/prometheus.yml has no scrape_config_files'
else
	pass 'ops/prometheus/prometheus.yml has no scrape_config_files'
fi

run env -u CLAWCTL_FLEET_JSON "$ROOT/ops/prometheus/install-prometheus.sh"
expect 'install-prometheus.sh refuses to run without a fleet.json' 1 has 'CLAWCTL_FLEET_JSON'

run env CLAWCTL_FLEET_JSON="$ROOT/ops/prometheus/fleet.example.json" CLAWCTL_PROMETHEUS_YML="$TMP/no-such.yml" "$ROOT/ops/prometheus/install-prometheus.sh"
expect 'install-prometheus.sh refuses a missing Prometheus config' 1 has 'not found'

# --- ops/prometheus/install-grafana-docker.sh：沒有 hub.env 的主機也要走到 Docker 檢查，
# 退回 127.0.0.1，不能一句話都不說就結束。
mkdir -p "$TMP/grafana-home" "$TMP/grafana-bin"
printf '#!/bin/sh\nexit 1\n' >"$TMP/grafana-bin/docker"
chmod +x "$TMP/grafana-bin/docker"
run env -u CLAWCTL_GRAFANA_ADDR HOME="$TMP/grafana-home" PATH="$TMP/grafana-bin:$PATH" "$ROOT/ops/prometheus/install-grafana-docker.sh"
expect 'install-grafana-docker.sh without a hub.env reaches the Docker check' 1 has 'Cannot connect to docker daemon'

# 資料卷留著改過的密碼：重跑時登入被拒要直接講登入，不能說成「資料源沒有 provision」。
# docker 與 curl 都是替身：docker 一律成功；curl 只在 admin:secret 時讓 /api/user 回 200。
mkdir -p "$TMP/grafana-home2" "$TMP/grafana-bin2"
printf '#!/bin/sh\nexit 0\n' >"$TMP/grafana-bin2/docker"
cat >"$TMP/grafana-bin2/curl" <<'STUB'
#!/bin/sh
case "$*" in
*admin:secret*/api/user*) printf 200 ;;
*/api/user*) printf 401 ;;
*/api/datasources/uid/clawctl-prom*) printf '{"uid":"clawctl-prom"}' ;;
*/api/search*) printf '[{"title":"clawctl"}]' ;;
*) printf 200 ;;
esac
STUB
chmod +x "$TMP/grafana-bin2/docker" "$TMP/grafana-bin2/curl"
run env -u CLAWCTL_GRAFANA_ADDR -u GF_ADMIN -u GF_PASS HOME="$TMP/grafana-home2" PATH="$TMP/grafana-bin2:$PATH" "$ROOT/ops/prometheus/install-grafana-docker.sh"
expect 'install-grafana-docker.sh names a rejected Grafana login' 1 has 'Grafana rejected the login admin (HTTP 401). Export GF_PASS'
run env -u CLAWCTL_GRAFANA_ADDR -u GF_ADMIN GF_PASS=secret HOME="$TMP/grafana-home2" PATH="$TMP/grafana-bin2:$PATH" "$ROOT/ops/prometheus/install-grafana-docker.sh"
expect 'install-grafana-docker.sh verifies provisioning with GF_PASS' 0 has_both 'Dashboard ✓' 'Reruns of this script log in with GF_ADMIN / GF_PASS'

# --- ops/prometheus/listen.sh: tailnet address, defaults edits, systemd retry.
# Sourced only inside bash -c so this script's own shell state stays put.
# A real tailscale may be in /usr/bin or /bin, so the PATH for these
# checks is a stub directory (or, when tailscale must be absent, symlinks to
# the other tools and no tailscale binary).
listen_bash=$(command -v bash)
listen_sh=$ROOT/ops/prometheus/listen.sh
mkdir -p "$TMP/listen-bin" "$TMP/listen-nostail" "$TMP/listen"
cat >"$TMP/listen-bin/tailscale" <<'EOF'
#!/bin/sh
printf '%s' "${TAILSCALE_FIXTURE-}"
EOF
cat >"$TMP/listen-bin/ip" <<'EOF'
#!/bin/sh
printf '%s' "${IP_FIXTURE-}"
EOF
chmod 755 "$TMP/listen-bin/tailscale" "$TMP/listen-bin/ip"
ln -s /bin/grep "$TMP/listen-bin/grep"
ln -s /bin/grep "$TMP/listen-nostail/grep"
ln -s "$TMP/listen-bin/ip" "$TMP/listen-nostail/ip"

listen_output_eq() { [ "$output" = "$1" ]; }
listen_bytes() {
	local got
	got=$(cat -- "$1"; printf x)
	got=${got%x}
	[ "$got" = "$2" ]
}
listen_ip_line() {
	printf '%s\n' "2: tailscale0    inet $1/32 scope global tailscale0"
}

run env CLAWCTL_MONITOR_ADDR=100.64.0.7 \
	IP_FIXTURE="$(listen_ip_line 100.64.0.7)" \
	PATH="$TMP/listen-bin" \
	"$listen_bash" -c 'set -euo pipefail; . "$1"; monitor_address' _ "$listen_sh"
expect 'listen.sh: monitor_address prints CLAWCTL_MONITOR_ADDR when the interface has it' 0 listen_output_eq '100.64.0.7'

run env -u CLAWCTL_MONITOR_ADDR \
	TAILSCALE_FIXTURE="$(printf '%s\n' '100.64.0.8' 'fd7a:115c:a1e0::8')" \
	IP_FIXTURE="$(listen_ip_line 100.64.0.8)" \
	PATH="$TMP/listen-bin" \
	"$listen_bash" -c 'set -euo pipefail; . "$1"; monitor_address' _ "$listen_sh"
expect 'listen.sh: monitor_address uses the first line of tailscale ip -4' 0 listen_output_eq '100.64.0.8'

run env -u CLAWCTL_MONITOR_ADDR TAILSCALE_FIXTURE= PATH="$TMP/listen-bin" \
	"$listen_bash" -c 'set -euo pipefail; . "$1"; monitor_address' _ "$listen_sh"
expect 'listen.sh: monitor_address fails when tailscale prints nothing' 1 has 'No tailnet IPv4 address'

run env -u CLAWCTL_MONITOR_ADDR PATH="$TMP/listen-nostail" \
	"$listen_bash" -c 'set -euo pipefail; . "$1"; monitor_address' _ "$listen_sh"
expect 'listen.sh: monitor_address fails when tailscale is not on PATH' 1 has 'No tailnet IPv4 address'

run env CLAWCTL_MONITOR_ADDR=100.64.0.999 PATH="$TMP/listen-bin" \
	"$listen_bash" -c 'set -euo pipefail; . "$1"; monitor_address' _ "$listen_sh"
expect 'listen.sh: monitor_address rejects an octet above 255' 1 has 'must be an IPv4 address: 100.64.0.999'

run env CLAWCTL_MONITOR_ADDR=100.64.0.7 \
	IP_FIXTURE="$(listen_ip_line 100.64.0.70)" \
	PATH="$TMP/listen-bin" \
	"$listen_bash" -c 'set -euo pipefail; . "$1"; monitor_address' _ "$listen_sh"
expect 'listen.sh: monitor_address rejects an interface address that only starts with it' 1 has 'No interface of this host has 100.64.0.7. '

run env CLAWCTL_MONITOR_ADDR=0.64.0.7 \
	IP_FIXTURE="$(listen_ip_line 100.64.0.7)" \
	PATH="$TMP/listen-bin" \
	"$listen_bash" -c 'set -euo pipefail; . "$1"; monitor_address' _ "$listen_sh"
expect 'listen.sh: monitor_address rejects an interface address that only ends with it' 1 has 'No interface of this host has 0.64.0.7. '

rm -f "$TMP/listen/missing" "$TMP/listen/missing.bak-t1"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address 127.0.0.1:9090' _ "$listen_sh" "$TMP/listen/missing"
listen_missing_ok() {
	listen_bytes "$TMP/listen/missing" 'ARGS="--web.listen-address=127.0.0.1:9090"
' && [ ! -e "$TMP/listen/missing.bak-t1" ]
}
expect 'listen.sh: set_args_flag creates ARGS in a missing file' 0 listen_missing_ok

printf '%s\n' '# comment' '' 'ARGS=""' >"$TMP/listen/comment"
cp -a "$TMP/listen/comment" "$TMP/listen/comment.orig"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address 127.0.0.1:9090' _ "$listen_sh" "$TMP/listen/comment"
listen_comment_ok() {
	listen_bytes "$TMP/listen/comment" '# comment

ARGS="--web.listen-address=127.0.0.1:9090"
' && cmp -s "$TMP/listen/comment.bak-t1" "$TMP/listen/comment.orig"
}
expect 'listen.sh: set_args_flag keeps comments and backs up the original' 0 listen_comment_ok

printf '%s\n' 'ARGS="--collector.textfile.directory=/x --web.listen-address=:9100"' >"$TMP/listen/replace"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address 100.64.0.7:9100' _ "$listen_sh" "$TMP/listen/replace"
listen_replace_ok() {
	listen_bytes "$TMP/listen/replace" 'ARGS="--collector.textfile.directory=/x --web.listen-address=100.64.0.7:9100"
'
}
expect 'listen.sh: set_args_flag replaces a FLAG= word' 0 listen_replace_ok

cp -a "$TMP/listen/replace" "$TMP/listen/replace.after"
run env STAMP=t2 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address 100.64.0.7:9100' _ "$listen_sh" "$TMP/listen/replace"
listen_already_ok() {
	has 'already set' &&
		[ ! -e "$TMP/listen/replace.bak-t2" ] &&
		cmp -s "$TMP/listen/replace" "$TMP/listen/replace.after"
}
expect 'listen.sh: set_args_flag reports already set and skips the backup' 0 listen_already_ok

printf '%s\n' 'ARGS="--web.listen-address 0.0.0.0:9100 --log.level=info"' >"$TMP/listen/twoword"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address 100.64.0.7:9100' _ "$listen_sh" "$TMP/listen/twoword"
listen_twoword_ok() {
	listen_bytes "$TMP/listen/twoword" 'ARGS="--log.level=info --web.listen-address=100.64.0.7:9100"
'
}
expect 'listen.sh: set_args_flag replaces the two-word form of a flag' 0 listen_twoword_ok

printf '%s\n' 'ARGS="--log.level=info"' >"$TMP/listen/emptyv"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --cluster.listen-address ""' _ "$listen_sh" "$TMP/listen/emptyv"
listen_emptyv_ok() {
	listen_bytes "$TMP/listen/emptyv" 'ARGS="--log.level=info --cluster.listen-address="
'
}
expect 'listen.sh: set_args_flag appends an empty value' 0 listen_emptyv_ok

printf '%s\n' "ARGS='x'" >"$TMP/listen/quoted"
cp -a "$TMP/listen/quoted" "$TMP/listen/quoted.orig"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address 127.0.0.1:9090' _ "$listen_sh" "$TMP/listen/quoted"
listen_quoted_ok() {
	has 'cannot edit ARGS' && cmp -s "$TMP/listen/quoted" "$TMP/listen/quoted.orig"
}
expect 'listen.sh: set_args_flag refuses a single-quoted ARGS line' 1 listen_quoted_ok

printf '%s\n' 'ARGS="--a=1"' 'ARGS="--b=2"' >"$TMP/listen/two"
cp -a "$TMP/listen/two" "$TMP/listen/two.orig"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address 127.0.0.1:9090' _ "$listen_sh" "$TMP/listen/two"
listen_two_ok() {
	has 'cannot edit ARGS' && cmp -s "$TMP/listen/two" "$TMP/listen/two.orig"
}
expect 'listen.sh: set_args_flag refuses two ARGS lines' 1 listen_two_ok

printf '%s\n' 'ARGS="--log.level=info"' >"$TMP/listen/space"
cp -a "$TMP/listen/space" "$TMP/listen/space.orig"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address "a b"' _ "$listen_sh" "$TMP/listen/space"
listen_space_ok() {
	has 'invalid value' && cmp -s "$TMP/listen/space" "$TMP/listen/space.orig"
}
expect 'listen.sh: set_args_flag rejects a value with whitespace' 1 listen_space_ok

printf '%s\n' 'ARGS=""' >"$TMP/listen/mode"
chmod 0640 "$TMP/listen/mode"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --web.listen-address 127.0.0.1:9090' _ "$listen_sh" "$TMP/listen/mode"
listen_mode_ok() {
	[ "$(stat -c '%a' "$TMP/listen/mode")" = 640 ] &&
		listen_bytes "$TMP/listen/mode" 'ARGS="--web.listen-address=127.0.0.1:9090"
'
}
expect 'listen.sh: set_args_flag keeps the existing file mode' 0 listen_mode_ok

printf '%s\n' '# keep' 'GF_PATHS_DATA=/var/lib/grafana' >"$TMP/listen/env"
run env STAMP=t1 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_env_line "$2" GF_SERVER_HTTP_ADDR 100.64.0.7' _ "$listen_sh" "$TMP/listen/env"
listen_env_ok() {
	listen_bytes "$TMP/listen/env" '# keep
GF_PATHS_DATA=/var/lib/grafana
GF_SERVER_HTTP_ADDR=100.64.0.7
'
}
expect 'listen.sh: set_env_line appends a missing variable' 0 listen_env_ok

printf '%s\n' '# keep' 'GF_SERVER_HTTP_ADDR=0.0.0.0' 'OTHER=1' 'GF_SERVER_HTTP_ADDR=10.0.0.1' >"$TMP/listen/env2"
run env STAMP=t18 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_env_line "$2" GF_SERVER_HTTP_ADDR 100.64.0.7' _ "$listen_sh" "$TMP/listen/env2"
listen_env2_ok() {
	listen_bytes "$TMP/listen/env2" '# keep
GF_SERVER_HTTP_ADDR=100.64.0.7
OTHER=1
' && listen_bytes "$TMP/listen/env2.bak-t18" '# keep
GF_SERVER_HTTP_ADDR=0.0.0.0
OTHER=1
GF_SERVER_HTTP_ADDR=10.0.0.1
'
}
expect 'listen.sh: set_env_line replaces the first assignment and drops later ones' 0 listen_env2_ok

run env STAMP=t19 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_env_line "$2" GF_SERVER_HTTP_ADDR 100.64.0.7' _ "$listen_sh" "$TMP/listen/env2"
listen_env_again_ok() {
	has 'already set' && [ ! -e "$TMP/listen/env2.bak-t19" ]
}
expect 'listen.sh: set_env_line reports already set and skips a new backup' 0 listen_env_again_ok

run env STAMP=t20 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_env_line "$2" GF_SERVER_HTTP_ADDR "100.64.0.7 x"' _ "$listen_sh" "$TMP/listen/env2"
listen_env_space_ok() {
	has 'invalid value for GF_SERVER_HTTP_ADDR: 100.64.0.7 x' &&
		listen_bytes "$TMP/listen/env2" '# keep
GF_SERVER_HTTP_ADDR=100.64.0.7
OTHER=1
' && [ ! -e "$TMP/listen/env2.bak-t20" ]
}
expect 'listen.sh: set_env_line rejects a value with whitespace' 1 listen_env_space_ok

# install-prometheus.sh and install-alertmanager.sh set two flags in one file under one STAMP.
printf '%s\n' '# site note' 'ARGS=""' >"$TMP/listen/twice"
run env STAMP=t21 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_args_flag "$2" --collector.textfile.directory /x; set_args_flag "$2" --web.listen-address 100.64.0.7:9100' _ "$listen_sh" "$TMP/listen/twice"
listen_twice_ok() {
	listen_bytes "$TMP/listen/twice" '# site note
ARGS="--collector.textfile.directory=/x --web.listen-address=100.64.0.7:9100"
' && listen_bytes "$TMP/listen/twice.bak-t21" '# site note
ARGS=""
'
}
expect 'listen.sh: set_args_flag keeps the first backup when one run edits a file twice' 0 listen_twice_ok

# install-grafana.sh backs the file up itself before it calls set_env_line under the same STAMP.
printf '%s\n' 'GF_PATHS_DATA=/var/lib/grafana' >"$TMP/listen/envkeep"
printf '%s\n' '# as the run found it' >"$TMP/listen/envkeep.bak-t22"
run env STAMP=t22 "$listen_bash" -c 'set -euo pipefail; . "$1"; set_env_line "$2" GF_SERVER_HTTP_ADDR 100.64.0.7' _ "$listen_sh" "$TMP/listen/envkeep"
listen_envkeep_ok() {
	listen_bytes "$TMP/listen/envkeep" 'GF_PATHS_DATA=/var/lib/grafana
GF_SERVER_HTTP_ADDR=100.64.0.7
' && listen_bytes "$TMP/listen/envkeep.bak-t22" '# as the run found it
'
}
expect 'listen.sh: set_env_line keeps a backup that the same run already made' 0 listen_envkeep_ok

# install-prometheus.sh keeps the scrape_config_files list that install-hub-probe.sh added.
mkdir -p "$TMP/listen/keep"
printf '%s\n' 'global: {}' 'scrape_configs: []' >"$TMP/listen/keep/new.yml"
printf '%s\n' '# site' 'scrape_configs: []' '' '# Scrape jobs added by other installers, one file each.' \
	'scrape_config_files:' '  - /etc/prometheus/scrape.d/*.yml' 'alerting: {}' >"$TMP/listen/keep/installed.yml"
run "$listen_bash" -c 'set -euo pipefail; . "$1"; keep_scrape_config_files "$2" "$3" >"$4"' _ "$listen_sh" \
	"$TMP/listen/keep/installed.yml" "$TMP/listen/keep/new.yml" "$TMP/listen/keep/out"
listen_keep_ok() {
	listen_bytes "$TMP/listen/keep/out" 'global: {}
scrape_configs: []

# Scrape jobs added by other installers, one file each.
scrape_config_files:
  - /etc/prometheus/scrape.d/*.yml
'
}
expect 'listen.sh: keep_scrape_config_files adds the installed scrape_config_files list' 0 listen_keep_ok

printf '%s\n' 'scrape_config_files:' '  - /srv/jobs/*.yml' >"$TMP/listen/keep/own.yml"
run "$listen_bash" -c 'set -euo pipefail; . "$1"; keep_scrape_config_files "$2" "$3" >"$4"; keep_scrape_config_files "$5" "$6" >"$7"' _ "$listen_sh" \
	"$TMP/listen/keep/installed.yml" "$TMP/listen/keep/own.yml" "$TMP/listen/keep/out-own" \
	"$TMP/listen/keep/missing.yml" "$TMP/listen/keep/new.yml" "$TMP/listen/keep/out-missing"
listen_keep_same_ok() {
	cmp -s "$TMP/listen/keep/own.yml" "$TMP/listen/keep/out-own" &&
		cmp -s "$TMP/listen/keep/new.yml" "$TMP/listen/keep/out-missing"
}
expect 'listen.sh: keep_scrape_config_files leaves a config with its own list, or without an installed one, as is' 0 listen_keep_same_ok

listen_dropin='# Written by ops/prometheus/listen.sh. grafana-server listens on the tailnet address,
# which exists only after Tailscale is up: retry every 5 seconds until it does.
[Unit]
After=tailscaled.service
StartLimitIntervalSec=0

[Service]
Restart=on-failure
RestartSec=5s
'
rm -rf "$TMP/listen/systemd"
run "$listen_bash" -c 'set -euo pipefail; . "$1"; retry_until_bound grafana-server "$2"; retry_until_bound grafana-server "$2"' _ "$listen_sh" "$TMP/listen/systemd"
listen_retry_ok() {
	local path="$TMP/listen/systemd/grafana-server.service.d/clawctl-listen.conf"
	listen_bytes "$path" "$listen_dropin" &&
		has "grafana-server restarts every 5 seconds until it can listen ($path)" &&
		has "grafana-server retry drop-in already present ($path)" &&
		[ "$(stat -c '%a' "$TMP/listen/systemd/grafana-server.service.d")" = 755 ] &&
		[ "$(stat -c '%a' "$path")" = 644 ]
}
expect 'listen.sh: retry_until_bound writes the drop-in and leaves an identical one in place' 0 listen_retry_ok

listen_exact_lines() {
	local file=$1 stripped line
	shift
	stripped=$(sed $'s/^\t*//' "$file")
	for line in "$@"; do
		if ! grep -Fxq -- "$line" <<<"$stripped"; then
			output="missing exact line in ${file}: ${line}"
			return 1
		fi
	done
}
rc=0
output=''
expect 'listen.sh: install-prometheus.sh sets the listen addresses' 0 \
	listen_exact_lines "$ROOT/ops/prometheus/install-prometheus.sh" \
	'set_args_flag /etc/default/prometheus --web.listen-address 127.0.0.1:9090' \
	'set_args_flag /etc/default/prometheus-node-exporter --web.listen-address "$ADDR:9100"' \
	'retry_until_bound prometheus-node-exporter'
prometheus_rules_installed() {
	local file=$ROOT/ops/prometheus/install-prometheus.sh
	grep -Fq 'for rule in "$RULES"/*.yml; do' "$file" &&
		grep -Fq '[ ! -f "$rule" ] || ! cmp -s "$rule" "/etc/prometheus/rules/${rule##*/}"' "$file" &&
		grep -Fq 'rule file not installed: %s' "$file" &&
		grep -Fq 'count=$((count + 1))' "$file" &&
		! grep -Fq -- '-ne "$want"' "$file"
}
expect 'listen.sh: install-prometheus.sh verifies each repository rule file' 0 prometheus_rules_installed
expect 'listen.sh: install-prometheus.sh keeps the installed scrape_config_files list' 0 \
	listen_exact_lines "$ROOT/ops/prometheus/install-prometheus.sh" \
	'keep_scrape_config_files /etc/prometheus/prometheus.yml "$PROM_YML" >"$NEW_YML"' \
	'install -m 0644 "$NEW_YML" /etc/prometheus/prometheus.yml'
expect 'listen.sh: install-alertmanager.sh sets the listen addresses' 0 \
	listen_exact_lines "$ROOT/ops/prometheus/install-alertmanager.sh" \
	'set_args_flag /etc/default/prometheus-alertmanager --web.listen-address 127.0.0.1:9093' \
	'set_args_flag /etc/default/prometheus-alertmanager --cluster.listen-address ""'
expect 'listen.sh: install-grafana.sh sets the listen address' 0 \
	listen_exact_lines "$ROOT/ops/prometheus/install-grafana.sh" \
	'set_env_line "$DEFAULTS" GF_SERVER_HTTP_ADDR "$ADDR"' \
	'retry_until_bound grafana-server'

listen_no_old_urls() {
	local f needle hit=""
	for f in install.sh install-prometheus.sh install-alertmanager.sh install-grafana.sh install-hub-probe.sh; do
		for needle in 'localhost:3000' 'localhost:9090/-/healthy' 'localhost:9100' 'localhost:9093/api'; do
			if grep -qF -- "$needle" "$ROOT/ops/prometheus/$f"; then
				hit="$hit ${f}:${needle}"
			fi
		done
	done
	if [ -n "$hit" ]; then
		output=$hit
		return 1
	fi
}
expect 'listen.sh: installers do not probe the moved localhost URLs' 0 listen_no_old_urls

# --- ops/check-metrics.sh：沒有 parser 的時候要**大聲**，不是安靜跳過。
#
# ⚠ 這一條守的是這個專案最在意的那種 bug：一支「因為缺工具所以什麼都沒做」
# 的驗證腳本，如果 exit 0，在 CI 或部署輸出上會跟「驗過了，沒問題」
# 長得一模一樣。所以它必須 exit 2，而且要印出怎麼把環境補起來。
#
# ⚠⚠ 這個測試的第一版是用清空 PATH + BASH_ENV 攔截 command -v 寫的 ——
# 因為當時 check-metrics.sh 對「人明講的 CLAWCTL_PY」不做檢查，只好從外面
# 把每一個 fallback 都遮掉。那個版本自己炸了（連 mktemp 都被 PATH 弄不見），
# 而且**還是打到了線上 Hub**（絕對路徑的 /tmp/promv 沒被遮到）。
# 一個測試需要那麼用力才問得到某條路徑，通常是那條路徑本身有問題 ——
# 所以修的是腳本，不是測試。現在指一個不能用的 python 就夠了。
run env CLAWCTL_PY=/bin/false "$CHECK_METRICS"
expect 'missing prometheus parser explicitly returns 2' 2 has "not 'passed'"
# ⚠ 而且要在**碰網路之前**就退出。這一條在防的是「驗證失敗了，
# 但它已經先去打了一輪線上 Hub」—— 測試不該有能力去戳正式環境。
expect 'missing parser must not touch network' 2 lacks '== Fetching'

# --- ops/notify-telegram.sh：它必須講出自己要用哪一份設定。
#
# ⚠⚠ 這幾條守的是 2026-09-04 在 sampleagent2 上實際量到的一個活的缺陷：
# 死人之鐘的**收件人取決於它是怎麼被叫的**。cron 的那一行設了
# CLAWCTL_NOTIFY_ENV=…/deadman.env；一個人 ssh 進去手動跑則沒有，
# 於是掉到 ~/.config/heartbeat-patrol.env —— 另一個 bot（實測 chat_id 相同，
# 所以訊息還是會出現在同一個聊天室裡，更難發現），
# 而且兩個檔案都定義 TELEGRAM_BOT_TOKEN/CHAT_ID，所以手動那條**會成功**。
#
# 「我手動跑過，有收到」因此完全不成立：你驗的是另一條路。
# 修法不是改優先序（那個優先序是對的），是讓它**說出來**。
#
# ⚠ 全部用空訊息驅動：設定來源那一行印在 body 讀取之前，
#   而空訊息在 curl 之前就退出 —— 所以這些測試不碰網路、不送任何訊息。
NOTIFY="$ROOT/ops/notify-telegram.sh"
NT="$TMP/notify-home"
mkdir -p "$NT/.config/clawctl"
printf 'TELEGRAM_BOT_TOKEN=fake-a\nTELEGRAM_CHAT_ID=1\n' >"$NT/.config/clawctl/notify.env"
printf 'TELEGRAM_BOT_TOKEN=fake-b\nTELEGRAM_CHAT_ID=2\n' >"$NT/.config/heartbeat-patrol.env"

run env -u CLAWCTL_NOTIFY_ENV HOME="$NT" "$NOTIFY" </dev/null
expect 'defaults to notify.env when unspecified' 1 has 'clawctl/notify.env'
expect 'notes fallback when unspecified' 1 has 'CLAWCTL_NOTIFY_ENV not specified'

run env HOME="$NT" CLAWCTL_NOTIFY_ENV="$NT/.config/heartbeat-patrol.env" "$NOTIFY" </dev/null
expect 'uses explicitly specified env file' 1 has 'heartbeat-patrol.env'
expect 'does not warn when explicitly specified' 1 lacks 'CLAWCTL_NOTIFY_ENV not specified'

# sampleagent2 的實況：只有 heartbeat-patrol.env，沒有 notify.env
rm -f "$NT/.config/clawctl/notify.env"
run env -u CLAWCTL_NOTIFY_ENV HOME="$NT" "$NOTIFY" </dev/null
expect 'names heartbeat-patrol explicitly when only option' 1 has 'heartbeat-patrol.env'
expect 'warns about possible unintended recipient' 1 has 'different bot or chat than expected'

# ⚠ 這一條是上面每一條的前提：它們不准真的送出任何東西。
expect 'config resolution does not touch network' 1 has 'refusing to send'

# --- ops/notify-telegram.sh --check：不送訊息，只問管道通不通。
#
# ⚠ 用一支假的 curl 攔在 PATH 上，所以這些測試**完全不碰網路**，
# 而且能把 Telegram 的每一種回應都演一遍 —— 包括「token 被撤銷」，
# 那是真實環境裡最重要、也最沒辦法按需重現的一種。
cat >"$TMP/bin/curl" <<'FAKE'
#!/usr/bin/env bash
# notify-telegram.sh 把 URL（含 token）用 `curl -K -` 從 stdin 餵進來，
# 不放在 argv。假的 curl 照真的 curl 的規矩去讀 stdin，才知道要演哪個端點。
cfg=''
prev=''
for a in "$@"; do
	if [ "$prev" = "-K" ] && [ "$a" = "-" ]; then
		cfg=$(cat)
	fi
	prev=$a
done
# 把 argv 記下來，讓測試檢查 token 沒有出現在 ps 看得到的地方。
[ -z "${FAKE_CURL_ARGV:-}" ] || printf '%s\n' "$*" >>"$FAKE_CURL_ARGV"
mode=''
for a in "$@" "$cfg"; do
	case "$a" in
	*/getMe | */getMe\") mode=getMe ;;
	*/getChat | */getChat\") mode=getChat ;;
	*/sendMessage | */sendMessage\") mode=sendMessage ;;
	esac
done
case "${FAKE_CURL:-ok}" in
ok)
	case "$mode" in
	getMe) echo '{"ok":true,"result":{"username":"Fake_Bot"}}' ;;
	getChat) echo '{"ok":true,"result":{"type":"private","first_name":"Tester"}}' ;;
	sendMessage) echo '{"ok":true,"result":{"message_id":1}}' ;;
	esac
	;;
unauthorized) echo '{"ok":false,"error_code":401,"description":"Unauthorized"}' ;;
kicked) echo '{"ok":false,"error_code":403,"description":"Forbidden: bot was kicked"}' ;;
# ⚠ 故意把整個 argv 和 stdin 上的設定（含 URL、含 token）吐到 stderr ——
# 這是最壞情況。下面有測試專門檢查腳本沒有把它印出去。
netfail)
	echo "curl: (6) Could not resolve host -- $* $cfg" >&2
	exit 6
	;;
esac
FAKE
chmod +x "$TMP/bin/curl"

SEKRIT='SECRET-TOKEN-MUST-NOT-APPEAR'
ck() { # $1=FAKE_CURL 模式
	run env PATH="$TMP/bin:/usr/bin:/bin" FAKE_CURL="$1" \
		TELEGRAM_BOT_TOKEN="$SEKRIT" TELEGRAM_CHAT_ID=1 \
		"$NOTIFY" --check
}

ck ok
expect '--check reports bot username on success' 0 has 'Fake_Bot'
expect '--check reports delivery target on success' 0 has 'Tester'

# ⚠ token 被撤銷是這個模式存在的唯一理由。它必須 exit 非零 ——
# 一個「檢查完說沒事」的健檢，跟沒有健檢是同一件事。
ck unauthorized
expect '--check catches revoked token' 1 has 'Unauthorized'

# ⚠ getMe 過了不代表送得進去：bot 被踢出群組時 getMe 完全正常。
ck kicked
expect '--check catches bot cannot deliver to chat' 1 has 'kicked'
expect '--check explains kicked/deleted/typo symptoms' 1 has 'all look like this'

ck netfail
expect '--check reports network failure as network failure' 1 has 'cannot reach Telegram'

# ⚠⚠ 這一條守的是這個 repo 的紅線：curl 的錯誤訊息含整個 URL，URL 裡有 token。
# 這則輸出會被寫進 Hub 的 notifications 表、會進 syslog。
expect '--check never prints token' 1 lacks "$SEKRIT"

# ⚠ --check 必須用跟真的送出**同一份設定**。一支自己去找設定的健檢程式，
# 驗的是它自己那條路，不是半夜真的會走的那條 —— 那正是這一段要防的 bug。
printf 'TELEGRAM_BOT_TOKEN=fake-a\nTELEGRAM_CHAT_ID=1\n' >"$NT/.config/clawctl/notify.env"
run env -u CLAWCTL_NOTIFY_ENV PATH="$TMP/bin:/usr/bin:/bin" HOME="$NT" "$NOTIFY" --check
expect '--check uses identical config resolution' 0 has 'clawctl/notify.env'

# --- notify-telegram.sh：token 不准出現在 curl 的 argv。
#
# ⚠⚠ URL 是 https://api.telegram.org/bot<token>/<method>。放在 argv 的話，
# 每一次送出時同一台機器上任何人 `ps -ef` 都看得到 token。腳本改成
# `curl -K -` 從 stdin 給 URL；這幾條確認 argv 裡真的沒有 token，
# 而且送出路徑的 exit code 跟原本一樣。
ARGV_LOG="$TMP/curl-argv.log"
argv_clean() { [ -s "$ARGV_LOG" ] && ! grep -qF "$SEKRIT" "$ARGV_LOG"; }

: >"$ARGV_LOG"
run env PATH="$TMP/bin:/usr/bin:/bin" FAKE_CURL=ok FAKE_CURL_ARGV="$ARGV_LOG" \
	TELEGRAM_BOT_TOKEN="$SEKRIT" TELEGRAM_CHAT_ID=1 "$NOTIFY" --check
expect '--check passes when receiving URL from stdin' 0 has 'Fake_Bot'
expect '--check curl argv does not contain token' 0 argv_clean

nsend() { # $1=FAKE_CURL 模式；訊息從 stdin 進來
	: >"$ARGV_LOG"
	run env PATH="$TMP/bin:/usr/bin:/bin" FAKE_CURL="$1" FAKE_CURL_ARGV="$ARGV_LOG" \
		TELEGRAM_BOT_TOKEN="$SEKRIT" TELEGRAM_CHAT_ID=1 "$NOTIFY" <<<'早報測試'
}

nsend ok
expect 'exits 0 on successful delivery' 0 true
expect 'delivery curl argv does not contain token' 0 argv_clean
argv_has_text() { grep -qF 'text=早報測試' "$ARGV_LOG"; }
expect 'delivery passes message content to curl' 0 argv_has_text

nsend unauthorized
expect 'exits 1 and reports reason when Telegram rejects' 1 has 'Telegram rejected message: Unauthorized'
expect 'rejection curl argv does not contain token' 1 argv_clean

nsend netfail
expect 'exits 1 on delivery network failure' 1 has 'curl failed (exit 6)'
expect 'delivery failure never prints token' 1 lacks "$SEKRIT"

if bash "$ROOT/ops/docker/test-autopilot.sh"; then
	passed=$((passed + 1))
else
	failed=$((failed + 1))
fi

run bash "$ROOT/ops/docker/test-image-pins.sh"
expect 'ops/docker/test-image-pins.sh: every third-party image is pinned by digest' 0 has 'third-party image references pinned by digest'
mkdir -p "$TMP/pins/ops/docker"
printf 'FROM golang:1.27.5-bookworm@sha256:%064d AS build\nFROM build AS hub\nFROM busybox:1.38.0\n' 0 >"$TMP/pins/ops/docker/Dockerfile"
printf 'services:\n  tunnel:\n    image: cloudflare/cloudflared:latest@sha256:%064d\n' 0 >"$TMP/pins/compose.yml"
run bash "$ROOT/ops/docker/test-image-pins.sh" "$TMP/pins"
expect 'test-image-pins.sh names a tag without a digest and a pinned :latest' 1 \
	has_both 'ops/docker/Dockerfile:3: busybox:1.38.0 is not pinned' 'compose.yml:3: cloudflare/cloudflared:latest@sha256:'

# A stand-in for Litestream: its first copy of the database is a .tmp file that
# becomes the first L0 file after LSLOCK_COPY seconds. LSLOCK_HOLD=1 holds the
# write lock for that time, as Litestream 0.5.20 and 0.5.21 do.
mkdir -p "$TMP/lslock"
cat >"$TMP/lslock/litestream" <<'EOF'
#!/usr/bin/env python3
import os, pathlib, re, sqlite3, sys, time
if sys.argv[1:] == ["version"]:
    print("v0.0.0-stand-in")
    sys.exit(0)
config = pathlib.Path(sys.argv[sys.argv.index("-config") + 1]).read_text()
db = pathlib.Path(re.search(r"path: (\S+)", config).group(1))
time.sleep(0.3)
con = sqlite3.connect(db, timeout=5, isolation_level=None)
if os.environ.get("LSLOCK_HOLD") == "1":
    con.execute("BEGIN IMMEDIATE")
ltx = db.parent / (".%s-litestream" % db.name) / "ltx" / "0"
ltx.mkdir(parents=True)
first = ltx / "0000000000000001-0000000000000001.ltx"
partial = ltx / (first.name + ".tmp")
partial.write_bytes(b"copy")
time.sleep(float(os.environ.get("LSLOCK_COPY", "1.5")))
partial.rename(first)
if con.in_transaction:
    con.execute("ROLLBACK")
time.sleep(600)
EOF
chmod 0755 "$TMP/lslock/litestream"
run env TMPDIR="$TMP" bash "$ROOT/ops/docker/test-litestream-write-lock.sh" "$TMP/lslock/litestream" 8
expect 'test-litestream-write-lock.sh passes a Litestream that lets the writer commit during the copy' 0 \
	has 'ok - Litestream let the writer commit while it copied the database'
run env TMPDIR="$TMP" LSLOCK_HOLD=1 bash "$ROOT/ops/docker/test-litestream-write-lock.sh" "$TMP/lslock/litestream" 8
expect 'test-litestream-write-lock.sh fails a Litestream that holds the write lock for the copy' 1 \
	has 'FAIL: the writer could not commit for'
run env TMPDIR="$TMP" LSLOCK_HOLD=1 LSLOCK_COPY=0.2 bash "$ROOT/ops/docker/test-litestream-write-lock.sh" "$TMP/lslock/litestream" 8
expect 'test-litestream-write-lock.sh fails a copy too short to tell a held lock' 1 \
	has 'give more MiB so a held lock can be seen'

if bash "$ROOT/ops/test-fly.sh"; then
	passed=$((passed + 1))
else
	failed=$((failed + 1))
fi

if bash "$ROOT/ops/test-oci.sh"; then
	passed=$((passed + 1))
else
	failed=$((failed + 1))
fi

if bash "$ROOT/ops/test-gcp.sh"; then
	passed=$((passed + 1))
else
	failed=$((failed + 1))
fi

for disk_suite in ops/test-disk-actions.sh ops/test-disk-safe-v2.sh ops/test-disk-deep-report.sh; do
	if bash "$ROOT/$disk_suite"; then
		passed=$((passed + 1))
	else
		failed=$((failed + 1))
	fi
done

if bash "$ROOT/ops/test-disk-clean.sh"; then
	passed=$((passed + 1))
else
	failed=$((failed + 1))
fi

if bash "$ROOT/ops/test-ci-race-shard.sh"; then
	passed=$((passed + 1))
else
	failed=$((failed + 1))
fi

# Includes the root applier fixture suite in ops/fleet/applier/test.sh.

if bash "$ROOT/ops/join/test.sh"; then
 passed=$((passed + 1))
else
 failed=$((failed + 1))
fi

for fleet_test in "$ROOT"/ops/fleet/*/test.sh; do
	[ -f "$fleet_test" ] || continue
	if bash "$fleet_test"; then
		passed=$((passed + 1))
	else
		failed=$((failed + 1))
	fi
done

# Every ops test suite runs either here or in CI.
unwired=
for suite in "$ROOT"/ops/test-*.sh "$ROOT"/ops/*/test-*.sh; do
	[ -f "$suite" ] || continue
	suite=${suite#"$ROOT"/}
	[ "$suite" = ops/test-ops.sh ] && continue
	grep -q -F "$suite" "$ROOT/ops/test-ops.sh" "$ROOT/.github/workflows/ci.yml" "$ROOT/.github/workflows/ai-policy-lab.yml" || unwired="$unwired $suite"
done
if [ -z "$unwired" ]; then
	passed=$((passed + 1))
else
	printf 'FAIL ops test suites that neither ops/test-ops.sh nor CI runs:%s\n' "$unwired" >&2
	failed=$((failed + 1))
fi

printf '\npassed: %s, failed: %s\n' "$passed" "$failed"
if [ "$failed" -ne 0 ]; then
	exit 1
fi
