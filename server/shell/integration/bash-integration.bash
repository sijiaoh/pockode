# Pockode's shell integration for bash, loaded with `bash --rcfile <this> -i`.
# It must run on bash 3.2 (/bin/bash on macOS). The contract it implements is
# docs/shell.md, "Shell integration" and "Markers".
#
# Everything here runs under whatever options the user's files set: no unset
# variable is read bare (set -u), the DEBUG trap returns 0 on every path
# (under extdebug a non-zero status skips the command about to run), and
# nothing of ours stays exported (set -a).

# The nonce arrives on fd 3, not in the environment, which other processes
# of the user can read (/proc/<pid>/environ). It is kept in a variable that
# is never exported, before any of the user's files run, so no child process
# can sign a marker.
__pockode_nonce=
if [ "${POCKODE_SHELL_NONCE_FD-}" = 3 ]; then
	read -r __pockode_nonce <&3
	exec 3<&-
	export -n __pockode_nonce
fi
unset POCKODE_SHELL_NONCE_FD

# --rcfile is ignored by a login shell, so the login part is done here, as
# bash would: /etc/profile, then the first of the user's login files.
if [ -r /etc/profile ]; then . /etc/profile; fi
if [ -r ~/.bash_profile ]; then . ~/.bash_profile
elif [ -r ~/.bash_login ]; then . ~/.bash_login
elif [ -r ~/.profile ]; then . ~/.profile
fi

if [ -n "$__pockode_nonce" ]; then

__pockode_gen=0
__pockode_started=
__pockode_armed=
__pockode_r=
__pockode_s=$'\033]6973;'"$__pockode_nonce;S"$'\007'
__pockode_ps0=

# The control characters and their \xHH spellings, built once so escaping a
# directory on every prompt is parameter expansion only.
__pockode_cc=()
__pockode_cx=()
__pockode_i=1
while [ "$__pockode_i" -lt 32 ]; do
	printf -v __pockode_h '%02x' "$__pockode_i"
	printf -v __pockode_c "\\x$__pockode_h"
	__pockode_cc[$__pockode_i]=$__pockode_c
	__pockode_cx[$__pockode_i]="\\x$__pockode_h"
	__pockode_i=$((__pockode_i + 1))
done
unset __pockode_i __pockode_h __pockode_c
__pockode_bs='\'
__pockode_bs2='\\'

# Sets __pockode_escaped to $1 with \ as \\ and every byte below 0x20 as \xHH.
__pockode_escape() {
	__pockode_escaped=${1//"$__pockode_bs"/"$__pockode_bs2"}
	case $__pockode_escaped in
	*[[:cntrl:]]*)
		local i=1
		while [ "$i" -lt 32 ]; do
			__pockode_escaped=${__pockode_escaped//"${__pockode_cc[i]}"/"${__pockode_cx[i]}"}
			i=$((i + 1))
		done
		;;
	esac
}

# First prompt hook: F, from the $? of the line that ran.
__pockode_precmd_first() {
	local s=$?
	if [ -n "$__pockode_started" ]; then
		__pockode_started=
		__pockode_escape "$PWD"
		builtin printf '\033]6973;%s;F;%s;%s\007' "$__pockode_nonce" "$s" "$__pockode_escaped"
	fi
	return $s
}

# Last prompt hook: a new gen, and the R riding on PS1. PS1 and PS0 hold only
# variable names, so the escaped directory is never decoded as a prompt
# escape, and a PS1 the user exports carries no nonce — in a child shell the
# names expand to nothing.
__pockode_precmd_last() {
	local s=$?
	__pockode_gen=$((__pockode_gen + 1))
	__pockode_escape "$PWD"
	__pockode_r=$'\033]6973;'"$__pockode_nonce;R;$__pockode_gen;$__pockode_escaped"$'\007'
	case ${PS1-} in
	*'\[${__pockode_r-}\]') ;;
	*) PS1=${PS1-}'\[${__pockode_r-}\]' ;;
	esac
	if [ -n "$__pockode_ps0" ]; then
		# S: PS0 is shown once a line has been read and is about to run — not
		# for an empty line, nor for one that does not parse. The subscript is
		# arithmetic, evaluated for its side effect: it marks the line started
		# without a fork, and expands to nothing.
		case ${PS0-} in
		*'${__pockode_null[__pockode_started=1]-}${__pockode_s-}') ;;
		*) PS0=${PS0-}'${__pockode_null[__pockode_started=1]-}${__pockode_s-}' ;;
		esac
	fi
	shopt -s promptvars
	__pockode_armed=1
	case $- in
	*a*) export -n __pockode_nonce __pockode_r __pockode_s __pockode_escaped __pockode_gen __pockode_started __pockode_armed ;;
	esac
	return $s
}

__pockode_preexec() {
	__pockode_started=1
	builtin printf '%s' "$__pockode_s"
	return 0
}

if [ -n "${bash_preexec_imported-}${__bp_imported-}" ]; then
	preexec_functions+=(__pockode_preexec)
	# The ${…+…} form, because bash before 4.4 calls an empty array unset.
	precmd_functions=(__pockode_precmd_first ${precmd_functions[@]+"${precmd_functions[@]}"} __pockode_precmd_last)
else
	if [ "${BASH_VERSINFO[0]}" -gt 4 ] || { [ "${BASH_VERSINFO[0]}" -eq 4 ] && [ "${BASH_VERSINFO[1]}" -ge 4 ]; }; then
		__pockode_ps0=1
	else
		# Before 4.4 there is no PS0, so "a line is about to execute" is the
		# DEBUG trap, armed by the last prompt hook so it fires once per line.
		# A prompt drawn again for an empty line or a Ctrl-C runs
		# PROMPT_COMMAND while still armed; its first command is ours, which is
		# how that is told apart. The trap does not fire for a line that
		# starts with a subshell or a function definition: a known limit.
		__pockode_debug() {
			[ -n "$__pockode_armed" ] || return 0
			# extdebug turns on function tracing, and the trap then fires
			# inside functions too — ours included. Only a line's own commands
			# count.
			[ -z "${FUNCNAME[1]-}" ] || return 0
			[ -z "${COMP_LINE-}" ] || return 0
			__pockode_armed=
			case $BASH_COMMAND in
			__pockode_precmd_first*) return 0 ;;
			esac
			__pockode_preexec
			return 0
		}
		trap '__pockode_debug' DEBUG
	fi
	case "$(declare -p PROMPT_COMMAND 2>/dev/null)" in
	"declare -a"*)
		PROMPT_COMMAND=(__pockode_precmd_first "${PROMPT_COMMAND[@]}" __pockode_precmd_last)
		;;
	*)
		PROMPT_COMMAND=__pockode_precmd_first$'\n'${PROMPT_COMMAND:+$PROMPT_COMMAND$'\n'}__pockode_precmd_last
		# A child bash would inherit names of functions it does not have.
		export -n PROMPT_COMMAND
		;;
	esac
fi

# After every startup file, so an `export EDITOR=vim` there cannot bring back
# a program that waits forever for a screen.
export PAGER=cat GIT_PAGER=cat GIT_EDITOR=false EDITOR=false VISUAL=false GIT_MERGE_AUTOEDIT=no

fi
