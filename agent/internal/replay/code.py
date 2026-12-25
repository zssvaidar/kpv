# Runs one custom-code step's Python file for one message of a local replay
# (#29). internal/replay/code.go sends this script to python3 on stdin,
# followed by one line kpv_call("<base64 of the request JSON>").
#
# It copies the deployed runtime's behaviour (internal/codegen/python/
# templates/runtime.py.tmpl: Message, serialize_payload, CustomCode,
# _check_message, _load_custom_code), so a change there is a change here. The
# answer is the request's nonce and then one JSON object, written to the
# stdout this process started with; whatever the user's code raises or prints
# never reaches it.

import base64
import importlib.util
import json
import os
import re
import sys
import threading


class Message:
    """What the user's function sees. topic, partition and offset are
    read-only; key, value, headers and timestamp may be changed in place."""

    __slots__ = ("key", "value", "headers", "timestamp", "_topic", "_partition", "_offset")

    def __init__(self, topic, partition, offset, key, value, headers, timestamp):
        self._topic = topic
        self._partition = partition
        self._offset = offset
        self.key = key
        self.value = value
        self.headers = headers
        self.timestamp = timestamp

    @property
    def topic(self):
        return self._topic

    @property
    def partition(self):
        return self._partition

    @property
    def offset(self):
        return self._offset


class _Failure(Exception):
    def __init__(self, outcome):
        Exception.__init__(self, outcome)
        self.outcome = outcome


def _integral(value):
    if type(value) is float and value.is_integer() and abs(value) <= 9007199254740992.0:
        return int(value)
    if type(value) is dict:
        return {k: _integral(v) for k, v in value.items()}
    if type(value) is list:
        return [_integral(v) for v in value]
    return value


def _json_bytes(value):
    text = json.dumps(value, separators=(",", ":"), ensure_ascii=False, allow_nan=False)
    try:
        return text.encode("utf-8")
    except UnicodeEncodeError:
        return json.dumps(value, separators=(",", ":"), allow_nan=False).encode("ascii")


def _serialized(value, text_output):
    """The value as JSON, or an error for one the deployed runtime's
    serialize_payload refuses. A text value is its JSON string here."""
    if text_output:
        if type(value) is not str:
            raise TypeError("a text value is not a string")
        return _json_bytes(value)
    if type(value) is dict:
        for key in value:
            if type(key) is not str:
                raise TypeError("a member name is not a string")
    return _json_bytes(_integral(value))


def _decoded(field):
    return None if field is None else base64.b64decode(field)


def _encoded(field):
    return None if field is None else base64.b64encode(field).decode("ascii")


def _load(directory, relative_path, entrypoint):
    """The user's function: the file loaded once by its path, the pipeline
    directory first on sys.path."""
    try:
        os.chdir(directory)
        if not sys.path or sys.path[0] != directory:
            sys.path.insert(0, directory)
        location = os.path.join(directory, *relative_path.split("/"))
        name = "kpv_user_" + re.sub(r"[^A-Za-z0-9_]", "_", relative_path[: -len(".py")])
        if not os.path.isfile(location):
            raise FileNotFoundError(relative_path)
        spec = importlib.util.spec_from_file_location(name, location)
        module = importlib.util.module_from_spec(spec)
        sys.modules[name] = module
        spec.loader.exec_module(module)
    except BaseException:  # noqa: B036 - the user's code failing to load
        raise _Failure("customCodeMissing") from None
    try:
        function = getattr(module, entrypoint, None)
    except BaseException:  # noqa: B036 - a module's own __getattr__
        function = None
    if not callable(function):
        raise _Failure("entrypointMissing")
    return function


def _call(function, message, timeout_ms):
    if not timeout_ms:
        try:
            return function(message)
        except BaseException:  # noqa: B036 - the user's code, any way it fails
            raise _Failure("raised") from None
    outcome = {}

    def call():
        try:
            outcome["result"] = function(message)
        except BaseException:  # noqa: B036
            outcome["raised"] = True

    worker = threading.Thread(target=call, daemon=True)
    worker.start()
    worker.join(timeout_ms / 1000.0)
    if worker.is_alive():
        raise _Failure("timeout")
    if outcome.get("raised"):
        raise _Failure("raised")
    return outcome.get("result")


def _checked(message, text_output):
    """The changed message as the answer, or invalidResult for one the
    deployed runtime's _check_message refuses."""
    try:
        if message.key is not None and type(message.key) is not bytes:
            raise TypeError("a key is not bytes")
        if type(message.headers) is not list:
            raise TypeError("the headers are not a list")
        for header in message.headers:
            if type(header) not in (tuple, list) or len(header) != 2:
                raise TypeError("a header is not a name and a value")
            name, value = header
            if type(name) is not str or (value is not None and type(value) is not bytes):
                raise TypeError("a header is not a string and bytes")
        if type(message.timestamp) is not int or message.timestamp < 0:
            raise TypeError("a timestamp is not a non-negative integer")
        members = _json_bytes({
            "outcome": "ok",
            "key": _encoded(message.key),
            "headers": [[name, _encoded(value)] for name, value in message.headers],
            "timestamp": message.timestamp,
        })
        return members[:-1] + b',"value":' + _serialized(message.value, text_output) + b"}"
    except Exception:
        raise _Failure("invalidResult") from None


def _answer(request):
    try:
        function = _load(request["directory"], request["path"], request["entrypoint"])
        message = Message(
            request["topic"], request["partition"], request["offset"], _decoded(request["key"]),
            request["value"], [(name, _decoded(value)) for name, value in request["headers"]],
            request["timestamp"],
        )
        result = _call(function, message, request["timeoutMs"])
        if result is None:
            raise _Failure("dropped")
        if result is not message:
            raise _Failure("invalidResult")
        return _checked(message, request["textOutput"])
    except _Failure as failure:
        return _json_bytes({"outcome": failure.outcome})


def kpv_call(encoded):
    # The answer goes to a copy of fd 1, and fd 1 becomes stderr, before any
    # of the user's code runs: a print, and a raw write to fd 1, go to stderr.
    answer_fd = os.dup(1)
    os.dup2(2, 1)
    request = json.loads(base64.b64decode(encoded))
    remaining = memoryview(request["nonce"].encode("ascii") + _answer(request))
    while remaining:
        remaining = remaining[os.write(answer_fd, remaining):]
    # Not sys.exit: a thread the user's code left running, the timed-out call
    # included, must not hold the replay.
    os._exit(0)
