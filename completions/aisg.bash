_aisg() {
    local candidate current="${COMP_WORDS[COMP_CWORD]}"
    COMPREPLY=()
    if [[ ${COMP_WORDS[1]} == backup || ${COMP_WORDS[1]} == restore ]] && (( COMP_CWORD == 2 )); then
        while IFS= read -r candidate; do
            COMPREPLY+=("$candidate")
        done < <(compgen -f -- "$current")
        return
    fi
    while IFS= read -r candidate; do
        [[ $candidate == "$current"* ]] && COMPREPLY+=("$candidate")
    done < <(command "${COMP_WORDS[0]}" __complete words "${COMP_WORDS[@]:1:COMP_CWORD-1}" 2>/dev/null)
    return 0
}
complete -o filenames -F _aisg aisg
