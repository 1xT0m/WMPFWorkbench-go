'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const test = require('node:test');
const vm = require('node:vm');
const path = require('node:path');

const scriptPath = path.join(__dirname, 'devtools_filter_patch.js');
const script = fs.readFileSync(scriptPath, 'utf8');
const PARSE_RVA = 0x30c94f0;

// Mock frida pointer backed by a flat memory map keyed "id+off".
function makeEnv(memory) {
    function pointer(id, offset = 0) {
        return {
            id,
            offset,
            add(n) { return pointer(id, offset + n); },
            readPointer() { return memory.get(`${id}+${offset}`) || null; },
            readU32() { return memory.get(`${id}+${offset}`) || 0; },
            writeU32(value) { memory.set(`${id}+${offset}`, value); },
            isNull() { return memory.get(`${id}+${offset}`) === null; },
            toString() { return `${id}+${offset}`; },
        };
    }

    const callbacks = new Map();
    const events = [];
    const module = {name: 'flue.dll', base: pointer('base')};
    const context = {
        Process: {attachModuleObserver: observer => observer.onAdded(module)},
        Interceptor: {attach(address, value) { callbacks.set(address.offset, value); }},
        emit(event, data) { events.push({event, data}); },
        setInterval() { return 0; },
    };
    vm.runInNewContext(script, context, {filename: scriptPath});
    return {callbacks, events, pointer};
}

test('attaches to the flue parse function at 0x30c94f0', () => {
    const {callbacks, events} = makeEnv(new Map());
    assert.equal(callbacks.size, 1);
    assert.ok(callbacks.has(PARSE_RVA));
    assert.equal(events[0].event, 'devtools_filter.patched');
});

test('rewrites the parsed message tag 6 -> 0 so the filter forwards it', () => {
    const memory = new Map();
    memory.set('msg+8', 6);
    const {callbacks, pointer} = makeEnv(memory);
    const hook = callbacks.get(PARSE_RVA);
    const out = pointer('out');
    memory.set('out+0', pointer('msg'));
    hook.onEnter([out]);
    hook.onLeave();
    assert.equal(memory.get('msg+8'), 0);
});

test('leaves non-6 tags untouched', () => {
    const memory = new Map();
    memory.set('msg+8', 0x12);
    const {callbacks, pointer} = makeEnv(memory);
    const hook = callbacks.get(PARSE_RVA);
    const out = pointer('out');
    memory.set('out+0', pointer('msg'));
    hook.onEnter([out]);
    hook.onLeave();
    assert.equal(memory.get('msg+8'), 0x12);
});

test('ignores null parsed object without throwing', () => {
    const memory = new Map();
    const {callbacks, pointer} = makeEnv(memory);
    const hook = callbacks.get(PARSE_RVA);
    const out = pointer('out');
    memory.set('out+0', null);
    hook.onEnter([out]);
    assert.doesNotThrow(() => hook.onLeave());
});
