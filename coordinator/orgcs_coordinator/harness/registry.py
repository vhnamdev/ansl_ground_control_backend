"""Tool declaration, permissions and a small JSON-schema validator."""
from dataclasses import dataclass, field

READ, PROPOSE, STOP = 'READ', 'PROPOSE', 'STOP'
ALL_TYPES = ('uav', 'ugv', 'quadruped')
GROUND = ('ugv', 'quadruped')


class ToolError(Exception):
    def __init__(self, code, msg=''):
        super().__init__(msg or code)
        self.code, self.msg = code, msg or code


@dataclass
class Tool:
    name: str
    description: str
    params: dict                 # JSON schema (object)
    permission: str              # READ | PROPOSE | STOP
    run: object                  # run(state, args) -> dict
    phrases: dict = field(default_factory=dict)    # {vi|en|ko: [template with {ROBOT} {AREA} {TARGET} {TEAM}]}
    types: tuple = ALL_TYPES     # vehicle types allowed (hook)
    motion: bool = False         # moves the robot: the battery hook applies


def validate(schema, value, path='args'):
    t = schema.get('type')
    ok = {'object': lambda v: isinstance(v, dict), 'array': lambda v: isinstance(v, list),
          'string': lambda v: isinstance(v, str),
          'number': lambda v: isinstance(v, (int, float)) and not isinstance(v, bool),
          'integer': lambda v: isinstance(v, int) and not isinstance(v, bool),
          'boolean': lambda v: isinstance(v, bool)}
    if t and not ok[t](value):
        raise ToolError('bad_args', f'{path} must be {t}')
    if 'enum' in schema and value not in schema['enum']:
        raise ToolError('bad_args', f'{path} must be one of {schema["enum"]}')
    if t == 'object':
        props = schema.get('properties', {})
        for k in schema.get('required', []):
            if k not in value:
                raise ToolError('bad_args', f'{path}.{k} is required')
        for k, v in value.items():
            if k not in props:
                raise ToolError('bad_args', f'{path}.{k} is not a parameter')
            validate(props[k], v, f'{path}.{k}')
    if t == 'array':
        if len(value) < schema.get('minItems', 0):
            raise ToolError('bad_args', f'{path} needs at least {schema["minItems"]} items')
        for i, v in enumerate(value):
            validate(schema.get('items', {}), v, f'{path}[{i}]')
