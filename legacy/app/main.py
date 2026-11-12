#!/usr/bin/env python3

import sys
import os
import subprocess
import pwd
from functools import lru_cache
import concurrent.futures
import readline

#
# ANSI Color Codes
#
RED = "\033[31m"
GREEN = "\033[32m"
YELLOW = "\033[33m"
BLUE = "\033[34m"
MAGENTA = "\033[35m"
CYAN = "\033[36m"
RESET = "\033[0m"

#
# Built-in commands mapped to handler functions
#
builtin_commands = {
    "echo": "handle_echo",
    "exit": "handle_exit",
    "type": "handle_type",
    "pwd":  "handle_pwd",
    "cd":   "handle_cd",
}

# Some example subcommands for demonstration:
SUBCOMMANDS = {
    "git":    ["add", "commit", "push", "pull", "status", "checkout", "branch", "merge", "rebase"],
    "docker": ["build", "run", "ps", "exec", "start", "stop", "pull", "push", "logs"],
    # Add more subcommands if desired
}

# Global list of all commands for command-name completion
ALL_COMMANDS = []

# We'll store the current completion matches here
matches = []

def main():
    """
    Main shell loop: prints prompt, reads user input,
    parses command, and executes built-ins or external commands.
    """
    print_prompt()

    # Read input
    try:
        cmd_input = input().strip()
    except EOFError:
        # Handle Ctrl+D or end-of-file
        print()
        return

    if not cmd_input:
        return  # Empty command, just continue

    command_parts = cmd_input.split()
    command = command_parts[0]
    args = command_parts[1:]

    # Check if it's a built-in
    if command in builtin_commands:
        handler_function = globals()[builtin_commands[command]]
        handler_function(args, os.getcwd())
    else:
        # Search PATH for an executable
        found_command = find_executable(command)
        if found_command:
            subprocess.run([found_command] + args)
        else:
            print(f"{RED}{command}: command not found{RESET}")


#
# Built-in command handlers
#
def handle_echo(args, current_dir):
    print(" ".join(args))

def handle_exit(args, current_dir):
    sys.exit(0)

def handle_pwd(args, current_dir):
    print(os.getcwd().strip())

def handle_cd(args, current_dir):
    if not args or args[0] == "~":
        os.chdir(os.path.expanduser("~"))
    else:
        try:
            os.chdir(args[0])
        except FileNotFoundError:
            print(f"{RED}cd: {args[0]}: No such file or directory{RESET}")

def handle_type(args, current_dir):
    if not args:
        print("type: missing operand")
        return
    command = args[0]
    if command in builtin_commands:
        print(f"{command} is a shell builtin")
    else:
        found_command = find_executable(command)
        if found_command:
            print(f"{command} is {found_command}")
        else:
            print(f"{RED}{command}: not found{RESET}")


#
# PATH lookup with caching + concurrency
#
@lru_cache(maxsize=None)
def find_executable(command):
    """
    Check if a command exists in the system PATH.
    Uses a thread pool to speed up the search.
    """
    path = os.getenv("PATH")
    if path:
        paths = path.split(os.pathsep)
        with concurrent.futures.ThreadPoolExecutor() as executor:
            futures = {executor.submit(check_executable, p, command): p for p in paths}
            for future in concurrent.futures.as_completed(futures):
                result = future.result()
                if result:
                    return result
    return None

def check_executable(directory, command):
    """
    Check if the executable exists in the specified directory.
    """
    possible_path = os.path.join(directory, command)
    if os.path.isfile(possible_path) and os.access(possible_path, os.X_OK):
        return possible_path
    return None


#
# Prompt and Auto-Completion
#
def print_prompt():
    """
    Print a colorized prompt of the form:
    user@host:cwd$
    """
    username = os.getlogin()
    hostname = os.uname().nodename
    cwd = os.getcwd()
    sys.stdout.write(f"{GREEN}{username}{RESET}@{BLUE}{hostname}{RESET}:{YELLOW}{cwd}{RESET}$ ")
    sys.stdout.flush()

def init_autocomplete():
    """
    Gather built-in commands + all executables in PATH,
    then set up tab completion with readline.
    """
    all_executables = gather_all_executables()
    builtin_cmds = list(builtin_commands.keys())
    # Merge + sort (unique)
    ALL_COMMANDS[:] = sorted(set(all_executables + builtin_cmds))

    readline.set_completer(completer)
    readline.parse_and_bind("tab: complete")  # Enable Tab completion

def gather_all_executables():
    """
    Return a list of all executables found in the user's PATH.
    """
    path = os.getenv("PATH", "")
    executables = []
    if path:
        for directory in path.split(os.pathsep):
            if os.path.isdir(directory):
                for fname in os.listdir(directory):
                    fpath = os.path.join(directory, fname)
                    if os.path.isfile(fpath) and os.access(fpath, os.X_OK):
                        executables.append(fname)
    return executables

def file_completions(partial, only_dirs=False):
    """
    Return a list of files in the current directory
    that start with 'partial'.
    If 'only_dirs' is True, return only directories.
    """
    items = []
    for item in os.listdir("."):
        if only_dirs and not os.path.isdir(item):
            continue
        if partial == "":
            items.append(item)
        else:
            if item.startswith(partial):
                items.append(item)
    return items

def completer(text, state):
    """
    Return the next possible completion for 'text'.
    'state' is which match to return (0-based).
    """
    global matches
    # On the first completion attempt (state == 0), build a fresh list of matches
    if state == 0:
        buffer = readline.get_line_buffer()
        splitted = buffer.split()

        # If no input yet, or typing the first command
        if len(splitted) == 0 or (len(splitted) == 1 and not buffer.endswith(" ")):
            # Command completion
            if text == "":
                # If user typed nothing, show all commands
                matches = ALL_COMMANDS
            else:
                matches = [cmd for cmd in ALL_COMMANDS if cmd.startswith(text)]
        else:
            # Argument completion
            cmd = splitted[0]
            partial = splitted[-1] if not buffer.endswith(" ") else ""

            # 1) If 'cd' -> complete directories
            if cmd == "cd":
                matches = file_completions(partial, only_dirs=True)
            # 2) If the command is in SUBCOMMANDS, show those
            elif cmd in SUBCOMMANDS:
                subcmds = SUBCOMMANDS[cmd]
                if partial == "":
                    matches = subcmds
                else:
                    matches = [sc for sc in subcmds if sc.startswith(partial)]
            else:
                # Fallback to file completions
                matches = file_completions(partial, only_dirs=False)

    # Return the match for this 'state'
    try:
        return matches[state]
    except IndexError:
        return None


#
# Main Entry
#
if __name__ == "__main__":
    # 1) Initialize auto-completion
    init_autocomplete()

    # 2) Enter the shell loop indefinitely
    while True:
        main()
