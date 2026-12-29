"""Notes the functions of the project that run, with sys.monitoring.

A function costs one call for each test: its event is off until the next one.
Settings, in the environment: AFFECTED_ROOT, the project; AFFECTED_OUT, the file
to write; AFFECTED_TEST, the test running, for the processes that it starts.
"""
import atexit
import json
import os
import sys

TOOL = 4  # not one of those that debuggers and coverage.py reserve
ROOT = os.path.join(os.environ["AFFECTED_ROOT"], "")

ran = set()  # the functions since the last switch, as (file, Class.method)
known = set()  # those of the modules loaded
outside = set()  # those that ran while a module was loading: not for one test only
loading = []  # the code of the modules being loaded
collecting = None  # the test file that pytest loads
files = {}


def project_file(name):
    """The path in the project, or None."""
    if name not in files:
        path = os.path.realpath(name)
        inside = path.startswith(ROOT) and "site-packages" not in path and "dist-packages" not in path
        files[name] = path[len(ROOT):].replace(os.sep, "/") if inside else None
    return files[name]


def symbol(code):
    """Class.method for its code, and for that of the functions inside it."""
    return code.co_qualname.split(".<locals>")[0]


def learn(code, file):
    """Remembers the functions that a module defines."""
    for c in code.co_consts:
        if isinstance(c, type(code)):
            if not c.co_name.startswith("<"):
                known.add((file, symbol(c)))
            learn(c, file)


def is_loading():
    """Whether a module that is no test file is being loaded, up the stack."""
    while loading:
        frame = sys._getframe(2)
        while frame:
            if frame.f_code is loading[-1]:
                return project_file(loading[-1].co_filename) != collecting
            frame = frame.f_back
        loading.pop()
    return False


def on_start(code, _offset):
    file = project_file(code.co_filename)
    if file:
        if code.co_name == "<module>":
            learn(code, file)
            loading.append(code)
        elif loading and is_loading():
            outside.add((file, symbol(code)))
        else:
            ran.add((file, symbol(code)))
    return sys.monitoring.DISABLE


def on_throw(code, _offset, _exception):  # this event cannot be off
    file = project_file(code.co_filename)
    if file:
        ran.add((file, symbol(code)))


def switch():
    """Returns what ran since the last call, and starts again."""
    done = set(ran)
    ran.clear()
    sys.monitoring.restart_events()
    return done


def start():
    monitoring = sys.monitoring
    events = monitoring.events
    monitoring.use_tool_id(TOOL, "affected")
    monitoring.register_callback(TOOL, events.PY_START, on_start)
    monitoring.register_callback(TOOL, events.PY_RESUME, on_start)
    monitoring.register_callback(TOOL, events.PY_THROW, on_throw)
    monitoring.set_events(TOOL, events.PY_START | events.PY_RESUME | events.PY_THROW)


def save_child():
    """Leaves what a process ran for the one that started the test."""
    with open(f"{os.environ['AFFECTED_OUT']}.{os.getpid()}.child", "w") as f:
        json.dump([os.environ["AFFECTED_TEST"], sorted(switch() | outside), sorted(known)], f)


def start_child():
    start()
    atexit.register(save_child)
    follow_forks()


def follow_forks():
    """A child that multiprocessing forks ends without atexit."""
    from multiprocessing import util

    def forked(_):
        ran.clear()
        if os.environ.get("AFFECTED_TEST"):
            util.Finalize(None, save_child, exitpriority=-100)

    util.register_after_fork(start, forked)
