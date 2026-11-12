#!/usr/local/bin/python3.12

import subprocess
import os
import tempfile
import shutil


def run_shell_command(command):
    """
    Run a shell command in the custom shell and return the output.
    """
    process = subprocess.Popen(['python3', 'main.py'], stdin=subprocess.PIPE,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    stdout, stderr = process.communicate(command)
    return stdout, stderr


def test_echo():
    """
    Test the echo command.
    """
    print("Testing echo command...")
    expected_output = 'Hello, World!'
    output, error = run_shell_command('echo Hello, World!\nexit\n')
    print(f"Command: echo Hello, World!\nExpected: {
          expected_output}\nGot: {output.strip()}")
    assert expected_output in output, "Echo command failed"
    print("test_echo passed\n")


def test_pwd():
    """
    Test the pwd command.
    """
    print("Testing pwd command...")
    expected_output = os.getcwd()
    output, error = run_shell_command('pwd\nexit\n')
    print(f"Command: pwd\nExpected: {expected_output}\nGot: {output.strip()}")
    assert expected_output in output.strip(), "PWD command failed"
    print("test_pwd passed\n")


def test_cd():
    """
    Test the cd command.
    """
    print("Testing cd command...")
    temp_dir = tempfile.mkdtemp()
    try:
        expected_output = temp_dir
        output, error = run_shell_command(f'cd {temp_dir}\npwd\nexit\n')
        print(f"Command: cd {temp_dir}\nExpected: {
              expected_output}\nGot: {output.strip()}")
        assert expected_output in output.strip(), "CD command failed"
    finally:
        shutil.rmtree(temp_dir)
    print("test_cd passed\n")


def test_type():
    """
    Test the type command.
    """
    print("Testing type command for builtin...")
    expected_output = 'echo is a shell builtin'
    output, error = run_shell_command('type echo\nexit\n')
    print(f"Command: type echo\nExpected: {
          expected_output}\nGot: {output.strip()}")
    assert expected_output in output, "Type command failed for builtin"
    print("test_type for builtin passed\n")

    print("Testing type command for external command...")
    output, error = run_shell_command('type ls\nexit\n')
    print(f"Command: type ls\nExpected: ls is <path to ls>\nGot: {
          output.strip()}")
    assert '/bin/ls' in output or 'ls is' in output, "Type command failed for external command"
    print("test_type for external command passed\n")


def test_exit():
    """
    Test the exit command.
    """
    print("Testing exit command...")
    output, error = run_shell_command('exit\n')
    expected_output = '$ '
    print(f"Command: exit\nExpected: {expected_output}\nGot: {output.strip()}")
    assert output == expected_output, "Exit command failed"
    print("test_exit passed\n")


if __name__ == "__main__":
    try:
        test_echo()
        test_pwd()
        test_cd()
        test_type()
        test_exit()
        print("All tests passed!")
    except AssertionError as e:
        print(f"Test failed: {e}")
