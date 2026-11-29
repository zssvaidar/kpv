# Checks the emitted .py files:
#
#   python3 -I check.py <lowest Python, as 3.10> <file.py>...
#
# Each must parse with ast.parse at that feature version. Writes, as JSON,
# each file's imported top-level modules (relative imports as ".name"), and
# the standard library's module names.

import ast
import json
import sys

major, minor = (int(part) for part in sys.argv[1].split("."))
out = {"imports": {}, "stdlib": sorted(sys.stdlib_module_names)}
for path in sys.argv[2:]:
    with open(path, encoding="utf-8") as f:
        tree = ast.parse(f.read(), filename=path, feature_version=(major, minor))
    names = set()
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            names.update(alias.name.split(".")[0] for alias in node.names)
        elif isinstance(node, ast.ImportFrom):
            if node.level:
                if node.module:
                    names.add("." + node.module.split(".")[0])
                else:
                    names.update("." + alias.name for alias in node.names)
            else:
                names.add(node.module.split(".")[0])
    out["imports"][path] = sorted(names)
json.dump(out, sys.stdout)
