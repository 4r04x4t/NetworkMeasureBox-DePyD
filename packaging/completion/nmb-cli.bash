# bash completion for nmb-cli (package CLI-2; docs/cli/nmb-cli.md). Only fixed words: it runs
# no program and reads no file.
# shellcheck shell=bash

_nmb_cli_words() {
	mapfile -t COMPREPLY < <(compgen -W "$1" -- "$2")
}

_nmb_cli() {
	local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD - 1]} w
	if [[ $COMP_CWORD -ge 2 && ${COMP_WORDS[COMP_CWORD - 2]} == terms && $prev != list ]]; then
		_nmb_cli_words "ookla rtr ooni" "$cur" # terms show|accept|withdraw ENGINE
		return 0
	fi
	case "$prev" in
	nmb-cli | --json | --web) w="status speed latest outages config report llm logs show api run update selftest terms donate menu version help --json --web --help" ;;
	speed) w="run cancel results" ;;
	config) w="list get set" ;;
	terms) w="list show accept withdraw" ;;
	selftest) w="list plan start status answer abort watchdog" ;;
	plan | start) w="router pppoe auto" ;;
	answer) w="done failed skip" ;;
	latest) w="ookla cloudflare fastcom librespeed rtr iperf3 --json" ;;
	show) w="home speed outages events settings network components box update logs iperf" ;;
	api) w="/api/status /api/speed/results /api/outages /api/events /api/config /api/network/settings /api/system/components /api/box/info /api/update /api/dev/logs /api/iperf/servers /api/dev/log-levels /api/config/keys /api/system/updates /api/report/dossier" ;;
	run) w="speed.run speed.cancel update.check update.apply config.set" ;;
	llm) w="fresh --json" ;;
	update) w="--apply --yes --json" ;;
	--level) w="all trace debug info warn error" ;;
	-n | --lines | --grep)
		COMPREPLY=()
		return 0
		;;
	*) w="--json -n --level --grep --yes" ;;
	esac
	_nmb_cli_words "$w" "$cur"
}
complete -F _nmb_cli nmb-cli
