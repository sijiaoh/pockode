# Pockode's zsh shim. zsh is started with ZDOTDIR pointing here; each of these
# files sources the user's file of the same name with ZDOTDIR set to the
# user's value while it runs (docs/shell.md, "zsh").

typeset -g __pockode_shim_dir=$ZDOTDIR
# The nonce arrives on fd 3, not in the environment, which other processes
# of the user can read (/proc/<pid>/environ). It is never exported, so no
# child process can sign a marker.
if [[ ${POCKODE_SHELL_NONCE_FD-} == 3 ]]; then
	IFS= read -r __pockode_nonce <&3
	exec 3<&-
	typeset +x __pockode_nonce
fi
unset POCKODE_SHELL_NONCE_FD

if (( ${+POCKODE_USER_ZDOTDIR} )); then
	typeset -g __pockode_user_zdotdir=$POCKODE_USER_ZDOTDIR
fi

# Puts the user's ZDOTDIR in place — unset when they have none, as zsh would
# leave it — and names the directory their files are in.
__pockode_enter() {
	if (( ${+__pockode_user_zdotdir} )); then
		ZDOTDIR=$__pockode_user_zdotdir
	else
		unset ZDOTDIR
	fi
	typeset -g __pockode_user_dir=${ZDOTDIR:-$HOME}
}

# Reads the user's ZDOTDIR again, since a file of theirs may have moved the
# rest (`ZDOTDIR=~/.config/zsh` in .zshenv), and points zsh back at the shim.
__pockode_leave() {
	if (( ${+ZDOTDIR} )); then
		typeset -g __pockode_user_zdotdir=$ZDOTDIR
	else
		unset __pockode_user_zdotdir
	fi
	ZDOTDIR=$__pockode_shim_dir
}

__pockode_enter
[[ -r $__pockode_user_dir/.zshenv ]] && builtin source "$__pockode_user_dir/.zshenv"
__pockode_leave
