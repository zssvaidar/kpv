# The evaluate driver: imports a module of rendered expressions, one function
# per #90 evaluate case, and writes one outcome line per case.
#
#   python3 -I evaluate.py <pipeline directory> <cases module> <cases.json>
#
# cases.json is [{"name", "function", "format", "payload" (base64)}]; each
# line written is {"name", "value"} or {"name", "error"}.

import base64
import importlib
import importlib.util
import json
import os
import sys

pipeline_directory, module_path, cases_path = sys.argv[1:4]
package_directory = os.path.join(pipeline_directory, "generated")
spec = importlib.util.spec_from_file_location(
    "generated", os.path.join(package_directory, "__init__.py"),
    submodule_search_locations=[package_directory])
package = importlib.util.module_from_spec(spec)
sys.modules["generated"] = package
spec.loader.exec_module(package)
runtime = importlib.import_module("generated.runtime")

spec = importlib.util.spec_from_file_location("rendered", module_path)
rendered = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rendered)

with open(cases_path, encoding="utf-8") as f:
    cases = json.load(f)
for case in cases:
    payload = runtime.parse_payload(base64.b64decode(case["payload"]), case["format"])
    try:
        value = getattr(rendered, case["function"])(payload)
        line = {"name": case["name"], "value": value}
    except runtime.ExpressionError as failure:
        line = {"name": case["name"], "error": failure.kind}
    sys.stdout.write(json.dumps(line, allow_nan=False) + "\n")
