"""pytest plugin that notes which test runs which functions.

A test is (file, name): a function whatever its parameters, or a whole class.
"""
import glob
import json
import os

import pytest

import affected_trace as trace

with open(os.environ["AFFECTED_TESTS"]) as f:
    asked = {tuple(t) for t in json.load(f)}
progress = open(int(os.environ["AFFECTED_PROGRESS"]), "w", buffering=1)

runs = {}  # test -> the functions it ran
loads = {}  # test file -> the functions that loading it ran
shared = {}  # fixture of a module or a session -> the functions its setup ran
passed, failed = set(), set()

trace.start()
trace.follow_forks()


def test_of(item):
    file = os.path.realpath(item.path)
    if not file.startswith(trace.ROOT):
        return None
    chain = [n for n in item.listchain() if isinstance(n, (pytest.Class, pytest.Function))]
    if not chain:
        return None  # a doctest, or the test of another plugin
    name = getattr(chain[0], "originalname", None) or chain[0].name
    return file[len(trace.ROOT):].replace(os.sep, "/"), name


@pytest.hookimpl(hookwrapper=True, tryfirst=True)
def pytest_cmdline_main(config):
    if hasattr(config.option, "numprocesses"):  # xdist: other processes would run the tests
        config.option.numprocesses, config.option.dist, config.option.tx = 0, "no", []
    yield


@pytest.hookimpl(hookwrapper=True, tryfirst=True)
def pytest_make_collect_report(collector):
    trace.outside.update(trace.switch())
    trace.collecting = trace.project_file(str(collector.path))
    yield
    # What a test file runs when it loads counts for all its tests.
    loads.setdefault(trace.collecting, set()).update(trace.switch())
    trace.collecting = None


@pytest.hookimpl(trylast=True)
def pytest_collection_modifyitems(config, items):
    dropped = [i for i in items if test_of(i) not in asked]
    if dropped:
        items[:] = [i for i in items if test_of(i) in asked]
        config.hook.pytest_deselected(items=dropped)


@pytest.hookimpl(hookwrapper=True, tryfirst=True)
def pytest_fixture_setup(fixturedef):
    if fixturedef.scope == "function":
        yield
        return
    before = trace.switch()
    yield
    now = trace.switch()
    shared.setdefault(fixturedef, set()).update(now)
    trace.ran.update(before | now)


@pytest.hookimpl(hookwrapper=True, tryfirst=True)
def pytest_runtest_protocol(item):
    trace.outside.update(trace.switch())
    test = test_of(item)
    os.environ["AFFECTED_TEST"] = json.dumps(test)
    yield
    os.environ.pop("AFFECTED_TEST", None)
    runs.setdefault(test, set()).update(trace.switch())
    print(json.dumps(test), file=progress)


@pytest.hookimpl(tryfirst=True)
def pytest_runtest_teardown(item):
    # A shared fixture counts for all the tests that use it, not only for the
    # first, which sets it up.
    fixtures = [d for defs in item._fixtureinfo.name2fixturedefs.values() for d in defs]
    asked_for = getattr(getattr(item, "_request", None), "_fixture_defs", None) or {}
    for d in [*fixtures, *asked_for.values()]:
        trace.ran.update(shared.get(d, ()))


@pytest.hookimpl(hookwrapper=True)
def pytest_runtest_makereport(item):
    report = (yield).get_result()
    if report.failed:
        failed.add(test_of(item))
    elif report.when == "call" and (report.passed or hasattr(report, "wasxfail")):
        passed.add(test_of(item))


@pytest.hookimpl(hookwrapper=True, trylast=True)
def pytest_sessionfinish():
    yield
    trace.outside.update(trace.switch())
    out = os.environ["AFFECTED_OUT"]
    for name in glob.glob(glob.escape(out) + ".*.child"):
        with open(name) as f:
            test, ran, known = json.load(f)
        runs.setdefault(tuple(json.loads(test)), set()).update(map(tuple, ran))
        trace.known.update(map(tuple, known))
    with open(out, "w") as f:
        json.dump({
            "runs": [[test, sorted(ran | loads.get(test[0], set()))] for test, ran in runs.items() if test],
            "known": sorted(trace.known),
            "outside": sorted(trace.outside),
            "passed": sorted(passed - failed),
        }, f)
