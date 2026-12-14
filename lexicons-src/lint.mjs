#!/usr/bin/env node
/**
 * Lints emitted lexicon JSON files and applies fixes.
 *
 * Add new rules to the `rules` array below. Each rule receives a def and
 * returns true if it mutated the def.
 */
import { readdirSync, readFileSync, writeFileSync } from 'node:fs';

const ROOT = process.argv[2] ?? '../lexicons';

const rules = [
    {
        name: 'strip-invalid-permission-set-key',
        // prototypey 0.8.0 emits a stray `key: "literal:self"` on permission-set defs
        apply(def) {
            if (def?.type !== 'permission-set' || !('key' in def)) return false;
            delete def.key;
            return true;
        },
    },
];

function walk(dir) {
    return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
        const path = `${dir}/${entry.name}`;
        if (entry.isDirectory()) return walk(path);
        return path.endsWith('.json') ? [path] : [];
    });
}

const counts = Object.fromEntries(rules.map((r) => [r.name, 0]));

for (const file of walk(ROOT)) {
    const doc = JSON.parse(readFileSync(file, 'utf8'));
    let changed = false;

    for (const def of Object.values(doc.defs ?? {})) {
        for (const rule of rules) {
            if (rule.apply(def)) {
                counts[rule.name]++;
                changed = true;
            }
        }
    }

    if (changed) {
        writeFileSync(file, JSON.stringify(doc, null, '\t') + '\n');
    }
}

const applied = Object.entries(counts).filter(([, n]) => n > 0);
if (applied.length > 0) {
    for (const [name, n] of applied) {
        console.log(`  ✓ ${name}: ${n}`);
    }
}
