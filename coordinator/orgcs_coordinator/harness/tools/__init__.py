"""Tool registry: every module in this package exports TOOL."""
import importlib
import pkgutil

REGISTRY = {}
for _m in sorted(pkgutil.iter_modules(__path__), key=lambda m: m.name):
    _t = importlib.import_module(f'{__name__}.{_m.name}').TOOL
    REGISTRY[_t.name] = _t
