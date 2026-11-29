'use strict';
// Sources fix: the WMPF devtools filter drops applet messages whose
// executionContextId is not in sources_allow_context_ids_. Every outbound
// message is parsed with tag 6 (see
// docs/research/2026-11-30-devtools-filter-patch-plan.md), so
// Debugger.scriptParsed never reaches CDP clients and the DevTools Sources
// panel stays empty. flue.dll 5.10.7300.414: sub_1830C94F0
// (RVA 0x30c94f0, signature (out, a, b)) parses the payload into the message
// object; clearing the tag at obj+8 during its leave makes the filter take the
// direct-forward branch instead of the executionContext whitelist check.
const PARSE_RVA = 0x30c94f0;
let calls = 0, rewritten = 0, errors = 0;

Process.attachModuleObserver({onAdded(m) {
    if (m.name.toLowerCase() !== 'flue.dll') return;
    try {
        Interceptor.attach(m.base.add(PARSE_RVA), {
            onEnter(a) { this.out = a[0]; },
            onLeave() {
                try {
                    calls++;
                    const obj = this.out.readPointer();
                    if (obj.isNull()) return;
                    const tagAddr = obj.add(8);
                    if (tagAddr.readU32() === 6) {
                        tagAddr.writeU32(0);
                        rewritten++;
                    }
                } catch (e) {
                    errors++;
                }
            },
        });
        emit('devtools_filter.patched', {rva: PARSE_RVA, base: m.base.toString()});
        setInterval(function () {
            emit('devtools_filter.stats', {calls: calls, rewritten: rewritten, errors: errors});
        }, 30000);
    } catch (e) {
        emit('devtools_filter.error', {error: String(e)});
    }
}});
