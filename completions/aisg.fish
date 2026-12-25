function __aisg_candidates
    set -l words (commandline -opc)
    command $words[1] __complete words $words[2..-1] 2>/dev/null
end
complete -c aisg -f -a '(__aisg_candidates)'
complete -c aisg -F -n '__fish_seen_subcommand_from backup restore'
