# shellcheck shell=sh
# Helpers shared by the one-shot jobs in docker-compose.yml. POSIX sh only:
# these run under busybox (alpine), the postgres and redis images' sh, and the
# MinIO image's sh, none of which can be assumed to have bash.

log() {
	printf '[%s] %s\n' "${LOG_TAG:-burnerbyte}" "$*" >&2
}

die() {
	log "error: $*"
	exit 1
}

# read_secret FILE — print a secret file's content without a trailing newline,
# failing loudly if it is missing or empty rather than continuing with "".
read_secret() {
	[ -r "$1" ] || die "secret file $1 is missing or unreadable (did init-secrets run?)"
	_v=$(cat "$1")
	[ -n "$_v" ] || die "secret file $1 is empty"
	printf '%s' "$_v"
}

# urlencode STRING — percent-encode everything but RFC 3986 unreserved
# characters, so an operator-chosen password containing @, :, / or % still
# yields a valid DSN. Generated secrets are hex and pass through unchanged.
urlencode() {
	printf '%s' "$1" | od -An -v -tx1 | tr -s ' ' '\n' | while read -r _h; do
		[ -n "$_h" ] || continue
		case $_h in
		3[0-9] | 4[1-9a-f] | 5[0-9a] | 6[1-9a-f] | 7[0-9a] | 2d | 2e | 5f | 7e)
			# shellcheck disable=SC2059 # the format is the octal escape itself
			printf "\\$(printf '%03o' "0x$_h")"
			;;
		*)
			printf '%%%s' "$(printf '%s' "$_h" | tr 'a-f' 'A-F')"
			;;
		esac
	done
}
