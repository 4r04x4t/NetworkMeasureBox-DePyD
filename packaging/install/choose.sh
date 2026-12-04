# shellcheck shell=bash
# The component choice of install.sh (package COMP): the catalog copy components.tsv, the
# headless options (--components a,b, --recommended, --none) and the checklist on a terminal.
# Sourced after lib.sh, never run. The choice only names catalog ids; the work itself is done
# by nmb-components-apply, the same root helper the web page asks, so both agree.

ID_RE='^[a-z0-9][a-z0-9-]{0,31}$'

# cat_rows: the catalog lines "id rec bins units sysusers apt dnf program delegated" (tab
# separated), comments left out. A malformed catalog stops the install.
cat_rows() {
	awk -F'\t' '/^#/ || NF == 0 {next} NF != 9 {bad=1; exit} {print} END {exit bad}' "$CATALOG" ||
		die "the catalog $CATALOG is malformed"
}

# cat_get ID FIELD: one field (2..9) of a component; "-" is an empty field.
cat_get() {
	local v
	v=$(cat_rows | awk -F'\t' -v id="$1" -v f="$2" '$1 == id {print $f}')
	[ "$v" = - ] && v=''
	printf '%s' "$v"
}

# cat_installable: the ids the helper installs (not delegated), in catalog order.
cat_installable() { cat_rows | awk -F'\t' '$9 == "-" {print $1}'; }
cat_recommended() { cat_rows | awk -F'\t' '$9 == "-" && $2 == "1" {print $1}'; }
cat_delegated() { cat_rows | awk -F'\t' '$9 != "-" {print $1 " (" $9 ")"}'; }

# in_list WORD WORDS...: true when WORD is one of WORDS.
in_list() {
	local w=$1 x
	shift
	for x in "$@"; do [ "$x" = "$w" ] && return 0; done
	return 1
}

# choice_from_list "a,b": CHOSEN = those ids, checked against the catalog, no duplicates.
choice_from_list() {
	local id ids all
	mapfile -t all < <(cat_installable)
	IFS=, read -r -a ids <<<"$1"
	CHOSEN=()
	for id in "${ids[@]}"; do
		[ -n "$id" ] || continue
		[[ $id =~ $ID_RE ]] || die "component name '$id' is not a catalog id"
		in_list "$id" "${all[@]}" || die "unknown or delegated component '$id' (choose from: ${all[*]})"
		in_list "$id" "${CHOSEN[@]}" || CHOSEN+=("$id")
	done
}

# choose_tty: the checklist on the terminal; starts with the recommended ones ticked.
choose_tty() {
	local all n i line w on=()
	mapfile -t all < <(cat_installable)
	for i in "${!all[@]}"; do
		on[i]=0
		[ "$(cat_get "${all[i]}" 2)" = 1 ] && on[i]=1
	done
	while :; do
		say 'optional parts (the web page System > Components can change them later):'
		for i in "${!all[@]}"; do
			printf '  %2d [%s] %s\n' $((i + 1)) "$([ "${on[i]}" = 1 ] && echo x || echo ' ')" "${all[i]}" >/dev/tty
		done
		cat_delegated | sed 's/^/     -  on the web page: /' >/dev/tty
		printf 'numbers to switch, Enter to accept: ' >/dev/tty
		read -r line </dev/tty || line=''
		[ -n "$line" ] || break
		for w in ${line//,/ }; do
			if [[ $w =~ ^[0-9]+$ ]] && [ "$w" -ge 1 ] && [ "$w" -le "${#all[@]}" ]; then
				n=$((w - 1))
				on[n]=$((1 - on[n]))
			else
				printf '  "%s" is not a number of the list\n' "$w" >/dev/tty
			fi
		done
	done
	CHOSEN=()
	for i in "${!all[@]}"; do [ "${on[i]}" = 1 ] && CHOSEN+=("${all[i]}"); done
	return 0
}

# resolve_choice MODE LIST: MODE is list, recommended, none or ask (the checklist on a terminal;
# without one the install is refused: headless runs must say what they want).
resolve_choice() {
	case "$1" in
	list) choice_from_list "$2" ;;
	recommended) mapfile -t CHOSEN < <(cat_recommended) ;;
	none) CHOSEN=() ;;
	ask)
		if ! [ -t 0 ] || ! [ -r /dev/tty ]; then die 'no terminal: give --components a,b, --recommended or --none'; fi
		choose_tty
		;;
	*) die "internal: choice mode $1" ;;
	esac
}

# kit_sources ID: the kit files of a component as "kind name" lines (bin, unit, sysusers).
kit_sources() {
	local f
	for f in $(cat_get "$1" 3 | tr , ' '); do echo "bin $f"; done
	for f in $(cat_get "$1" 4 | tr , ' '); do echo "unit $f"; done
	for f in $(cat_get "$1" 5 | tr , ' '); do echo "sysusers $f"; done
}

# kit_src KIND NAME: where the install kit holds that file (binaries in --bin-dir).
kit_src() {
	case "$1" in
	bin) printf '%s/%s' "$BINSRC" "$2" ;;
	unit) printf '%s/systemd/%s' "$PKG_DIR" "$2" ;;
	sysusers) printf '%s/sysusers.d/%s' "$PKG_DIR" "$2" ;;
	esac
}

# check_chosen: every kit file of every chosen part is here (checked before any change).
check_chosen() {
	local id kind name miss=0
	for id in "${CHOSEN[@]}"; do
		while read -r kind name; do
			[ -r "$(kit_src "$kind" "$name")" ] || {
				printf 'nmb-install: check FAIL: component %s: %s is missing\n' "$id" "$(kit_src "$kind" "$name")" >&2
				miss=1
			}
		done < <(kit_sources "$id")
	done
	return "$miss"
}
