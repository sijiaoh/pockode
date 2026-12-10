__pockode_enter
[[ -r $__pockode_user_dir/.zshrc ]] && builtin source "$__pockode_user_dir/.zshrc"
__pockode_leave

if [[ -n ${__pockode_nonce-} ]]; then
	typeset -gi __pockode_gen=0
	typeset -g __pockode_started=

	# Sets REPLY to $1 with \ as \\ and every byte below 0x20 as \xHH, with
	# parameter expansion only so a prompt costs no fork.
	__pockode_escape() {
		setopt localoptions extendedglob
		REPLY=${1//\\/\\\\}
		REPLY=${REPLY//(#m)[$'\x01'-$'\x1f']/\\x${(l:2::0:)$(( [##16] #MATCH ))}}
	}

	# First prompt hook: F, from the $? of the line that ran.
	__pockode_precmd_first() {
		local s=$?
		if [[ -n $__pockode_started ]]; then
			__pockode_started=
			__pockode_escape "$PWD"
			builtin print -rn -- $'\e]6973;'"$__pockode_nonce;F;$s;$REPLY"$'\a'
		fi
		return $s
	}

	# Last prompt hook: one new gen per prompt, so an R for a prompt redrawn
	# without a new line being read is not taken for a new prompt.
	__pockode_precmd_last() {
		local s=$?
		(( __pockode_gen++ ))
		return $s
	}

	__pockode_preexec() {
		__pockode_started=1
		builtin print -rn -- $'\e]6973;'"$__pockode_nonce;S"$'\a'
	}

	# R: the line editor has started reading a line.
	__pockode_line_init() {
		__pockode_escape "$PWD"
		builtin print -rn -- $'\e]6973;'"$__pockode_nonce;R;$__pockode_gen;$REPLY"$'\a'
	}

	# PROMPT_SP pads a partial last line out to the terminal's width before
	# precmd runs, so its padding would land inside every block. It marks a
	# line that did not end in a newline, which a block already keeps as it is.
	setopt no_prompt_sp

	# Read with ${…-} so a user's NO_UNSET does not make the hooks an error.
	precmd_functions=(__pockode_precmd_first ${precmd_functions[@]-} __pockode_precmd_last)
	preexec_functions=(${preexec_functions[@]-} __pockode_preexec)
	autoload -Uz add-zle-hook-widget
	zle -N __pockode_line_init
	add-zle-hook-widget line-init __pockode_line_init
fi
