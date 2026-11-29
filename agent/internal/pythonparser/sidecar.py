"""kpv's Python parser sidecar (#38).

internal/parser's SidecarScript sends this file to `python3 -I -` on stdin,
followed by one line, kpv_parse("<the source in base64>"). kpv_parse reads the
source with the standard library's ast module, never runs it, and writes one
parser contract document (schema/parser.schema.json) to stdout. The patterns it
recognizes are in this package's CLAUDE.md. It reads no file and imports only
the standard library; it defines functions and runs nothing until the call.
"""

import ast
import base64
import io
import json
import re
import sys
import tokenize

CLIENT_MODULE = "confluent_kafka"
CONSTRUCTORS = ("Consumer", "Producer")
WHITESPACE = b" \t\r\n\f"
NO_CLIENT = "No confluent-kafka consumer or producer was recognized."
NEWLINE = re.compile(rb"\r\n|\r|\n")
SCOPES = (ast.FunctionDef, ast.AsyncFunctionDef, ast.Lambda, ast.ClassDef)


def kpv_parse(encoded):
    """Parse the base64 source and write the contract document to stdout."""
    source = b""
    try:
        source = base64.b64decode(encoded, validate=True)
        result = _parse(source)
    except Exception as error:  # RecursionError and MemoryError included
        result = _unparseable(
            source, "Python could not parse this file (%s)." % type(error).__name__
        )
    sys.stdout.write(json.dumps(result))
    sys.stdout.write("\n")
    sys.stdout.flush()


def _parse(source):
    text = source.decode("utf-8")
    bom = 0
    if text.startswith("﻿"):
        # ast refuses a BOM in a str; line 1's columns start after it.
        text = text[1:]
        bom = 3
    try:
        # A str, so a coding declaration is ignored: the bytes are UTF-8.
        tree = ast.parse(text, filename="<source>")
    except SyntaxError as error:
        message = error.msg or "invalid syntax"
        if error.lineno:
            message = "%s (line %d)" % (message, error.lineno)
        return _unparseable(source, message)
    starts = [bom] + [match.end() for match in NEWLINE.finditer(source)]

    def offset(line, column):
        return starts[line - 1] + column

    stages = _Analysis(tree, source, offset).stages()
    return _answer(source, stages)


def _trimmed(source, start, end):
    """The range of source[start:end] without its leading and trailing
    ASCII whitespace, or None when nothing is left."""
    piece = source[start:end]
    left = len(piece) - len(piece.lstrip(WHITESPACE))
    right = len(piece.rstrip(WHITESPACE))
    if right <= left:
        return None
    return {"start": start + left, "end": start + right}


def _answer(source, stages):
    stages.sort(key=lambda stage: stage["range"]["start"])
    regions = []
    position = 0
    for stage in stages:
        gap = _trimmed(source, position, stage["range"]["start"])
        if gap is not None:
            regions.append({"range": gap})
        position = stage["range"]["end"]
    gap = _trimmed(source, position, len(source))
    if gap is not None:
        regions.append({"range": gap})
    warnings = [] if stages else [{"message": NO_CLIENT}]
    return {
        "contract": 1,
        "status": "parsed",
        "stages": stages,
        "unrecognized": regions,
        "warnings": warnings,
    }


def _unparseable(source, message):
    whole = _trimmed(source, 0, len(source))
    return {
        "contract": 1,
        "status": "unparseable",
        "stages": [],
        "unrecognized": [] if whole is None else [{"range": whole}],
        "warnings": [{"message": message}],
    }


class _Scope:
    def __init__(self, node, parent):
        self.node = node
        self.parent = parent
        self.bindings = {}
        self.declared = set()
        self.star = False

    def bind(self, name, record):
        self.bindings.setdefault(name, []).append(record)


class _Analysis:
    """One walk over the tree recording, per scope, every binding of every
    name, then the stages. Iterative, so a deep tree does not recurse."""

    def __init__(self, tree, source, offset):
        self.source = source
        self.offset = offset
        self.module_body = set(id(statement) for statement in tree.body)
        self.module = _Scope(tree, None)
        self.global_names = set()
        self.statements = []  # (Expr statement, its scope)
        self._walk(tree)

    def _walk(self, tree):
        stack = [(child, self.module, None) for child in tree.body]
        while stack:
            node, scope, statement = stack.pop()
            if isinstance(node, ast.stmt):
                statement = node
            if isinstance(node, ast.Expr):
                self.statements.append((node, scope))
            if isinstance(node, SCOPES):
                inner = _Scope(node, scope)
                if not isinstance(node, ast.Lambda):
                    scope.bind(node.name, ("other", node, None))
                outer_fields = ["decorator_list", "bases", "keywords", "returns"]
                for field in outer_fields:
                    value = getattr(node, field, None)
                    for child in value if isinstance(value, list) else [value]:
                        if isinstance(child, ast.AST):
                            stack.append((child, scope, statement))
                arguments = getattr(node, "args", None)
                if isinstance(arguments, ast.arguments):
                    for default in arguments.defaults + arguments.kw_defaults:
                        if default is not None:
                            stack.append((default, scope, statement))
                    every = arguments.posonlyargs + arguments.args + arguments.kwonlyargs
                    every += [a for a in (arguments.vararg, arguments.kwarg) if a]
                    for argument in every:
                        inner.bind(argument.arg, ("other", argument, None))
                        if argument.annotation is not None:
                            stack.append((argument.annotation, scope, statement))
                body = node.body if isinstance(node.body, list) else [node.body]
                for child in body:
                    stack.append((child, inner, None))
                continue
            if isinstance(node, (ast.Global, ast.Nonlocal)):
                scope.declared.update(node.names)
                if isinstance(node, ast.Global):
                    self.global_names.update(node.names)
            elif isinstance(node, (ast.Import, ast.ImportFrom)):
                for alias in node.names:
                    if alias.name == "*":
                        scope.star = True
                        continue
                    bound = alias.asname or alias.name.split(".")[0]
                    scope.bind(bound, ("import", node, alias))
            elif isinstance(node, ast.Name) and isinstance(node.ctx, (ast.Store, ast.Del)):
                scope.bind(node.id, ("assign", statement, node))
            elif isinstance(node, ast.ExceptHandler) and node.name:
                scope.bind(node.name, ("other", node, None))
            else:
                for field in ("name", "rest"):
                    value = getattr(node, field, None)
                    if isinstance(value, str) and _is_pattern(node):
                        scope.bind(value, ("other", node, None))
            for child in ast.iter_child_nodes(node):
                stack.append((child, scope, statement))

    def _resolve(self, name, scope):
        """The one binding name refers to from scope, with the scope holding
        it, or None when there is not exactly one."""
        if name in scope.declared or scope.star:
            return None
        if scope is self.module and name in self.global_names:
            return None
        found = scope.bindings.get(name, [])
        if len(found) == 1:
            return found[0], scope
        if found or scope is self.module:
            return None
        parent = scope.parent
        while parent is not self.module:
            if name in parent.bindings or name in parent.declared or parent.star:
                return None
            parent = parent.parent
        if name in self.global_names or self.module.star:
            return None
        found = self.module.bindings.get(name, [])
        if len(found) == 1:
            return found[0], self.module
        return None

    def _constructor(self, call, scope):
        """Consumer or Producer when call constructs one from a module-level
        confluent_kafka import, else None."""
        function = call.func
        if isinstance(function, ast.Name):
            found = self._resolve(function.id, scope)
            if found is None:
                return None
            (kind, statement, alias), _ = found
            if (
                kind == "import"
                and isinstance(statement, ast.ImportFrom)
                and statement.module == CLIENT_MODULE
                and statement.level == 0
                and id(statement) in self.module_body
                and alias.name in CONSTRUCTORS
            ):
                return alias.name
            return None
        if isinstance(function, ast.Attribute) and isinstance(function.value, ast.Name):
            found = self._resolve(function.value.id, scope)
            if found is None:
                return None
            (kind, statement, alias), _ = found
            if (
                kind == "import"
                and isinstance(statement, ast.Import)
                and id(statement) in self.module_body
                and alias.name == CLIENT_MODULE
                and function.attr in CONSTRUCTORS
            ):
                return function.attr
        return None

    def _client(self, name, scope):
        """What name is bound to, exactly once, from the statement's scope:
        Consumer or Producer, else None."""
        found = self._resolve(name, scope)
        if found is None:
            return None
        (kind, statement, _), where = found
        if kind != "assign":
            return None
        if isinstance(statement, ast.Assign):
            if len(statement.targets) != 1 or not isinstance(statement.targets[0], ast.Name):
                return None
            value = statement.value
        elif isinstance(statement, ast.AnnAssign) and isinstance(statement.target, ast.Name):
            value = statement.value
        else:
            return None
        if not isinstance(value, ast.Call):
            return None
        return self._constructor(value, where)

    def _plain_string(self, node):
        """The value of node when it is one plain string literal: not an
        f-string, a concatenation, implicit or not, bytes or a name."""
        if not isinstance(node, ast.Constant) or type(node.value) is not str:
            return None
        start = self.offset(node.lineno, node.col_offset)
        end = self.offset(node.end_lineno, node.end_col_offset)
        try:
            segment = self.source[start:end].decode("utf-8")
            tokens = tokenize.generate_tokens(io.StringIO("(" + segment + ")").readline)
            strings = 0
            for token in tokens:
                if token.type == tokenize.STRING:
                    strings += 1
                elif token.type == tokenize.OP and token.string in "()":
                    continue
                elif token.type not in (tokenize.NL, tokenize.NEWLINE, tokenize.ENDMARKER):
                    return None
        except Exception:
            return None
        return node.value if strings == 1 else None

    def _topic(self, call, method):
        if method == "subscribe":
            if len(call.args) != 1 or call.keywords:
                return None
            topics = call.args[0]
            if not isinstance(topics, (ast.List, ast.Tuple)) or len(topics.elts) != 1:
                return None
            return self._plain_string(topics.elts[0])
        if any(keyword.arg is None for keyword in call.keywords):
            return None
        named = [keyword for keyword in call.keywords if keyword.arg == "topic"]
        if call.args:
            if isinstance(call.args[0], ast.Starred) or named:
                return None
            return self._plain_string(call.args[0])
        if len(named) != 1:
            return None
        return self._plain_string(named[0].value)

    def stages(self):
        out = []
        wanted = {"subscribe": ("Consumer", "kafkaSource"), "produce": ("Producer", "kafkaDestination")}
        for statement, scope in self.statements:
            call = statement.value
            if not isinstance(call, ast.Call) or not isinstance(call.func, ast.Attribute):
                continue
            method = call.func.attr
            receiver = call.func.value
            if method not in wanted or not isinstance(receiver, ast.Name):
                continue
            constructor, stage_type = wanted[method]
            if self._client(receiver.id, scope) != constructor:
                continue
            topic = self._topic(call, method)
            if topic is None:
                continue
            out.append(
                {
                    "type": stage_type,
                    "range": {
                        "start": self.offset(statement.lineno, statement.col_offset),
                        "end": self.offset(statement.end_lineno, statement.end_col_offset),
                    },
                    "configuration": {"topic": topic},
                }
            )
        return out


def _is_pattern(node):
    return type(node).__name__ in ("MatchAs", "MatchStar", "MatchMapping")
