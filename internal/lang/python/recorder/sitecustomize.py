"""Python loads this when it starts: a process that a test starts is noted too."""
import os
import sys

if os.environ.get("NEEDTEST_TEST") and hasattr(sys, "monitoring"):
    try:
        import needtest_trace

        needtest_trace.start_child()
    except Exception:  # never in the way of the program
        pass

# The sitecustomize of the environment, which this one hides.
here = os.path.dirname(os.path.abspath(__file__))
for folder in sys.path:
    path = os.path.join(folder, "sitecustomize.py")
    if os.path.abspath(folder) != here and os.path.isfile(path):
        with open(path) as f:
            exec(compile(f.read(), path, "exec"), {"__name__": "sitecustomize", "__file__": path})
        break
