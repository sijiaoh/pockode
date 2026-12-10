__pockode_enter
[[ -r $__pockode_user_dir/.zlogin ]] && builtin source "$__pockode_user_dir/.zlogin"
__pockode_leave

if [[ -n ${__pockode_nonce-} ]]; then
	# After every startup file, so an `export EDITOR=vim` there cannot bring
	# back a program that waits forever for a screen.
	export PAGER=cat GIT_PAGER=cat GIT_EDITOR=false EDITOR=false VISUAL=false GIT_MERGE_AUTOEDIT=no
fi

# zsh has read its last file: a zsh started from here loads the user's files,
# not the shim.
if (( ${+__pockode_user_zdotdir} )); then
	ZDOTDIR=$__pockode_user_zdotdir
else
	unset ZDOTDIR
fi
unset POCKODE_USER_ZDOTDIR __pockode_shim_dir __pockode_user_zdotdir __pockode_user_dir
unfunction __pockode_enter __pockode_leave
