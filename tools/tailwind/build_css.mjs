// Compiles the Tailwind utilities used by a set of source files into one
// static stylesheet, for pages whose CSP rules out Tailwind's browser runtime.
//
// Usage: node build_css.mjs <tailwind package.json> <out.css> <source>...

import { readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const [packageJSON, out, ...sources] = process.argv.slice(2);
if (!packageJSON || !out || sources.length === 0) {
	console.error("usage: build_css.mjs <tailwind package.json> <out.css> <source>...");
	process.exit(2);
}

const root = dirname(resolve(packageJSON));
const { compile } = await import(pathToFileURL(join(root, "dist", "lib.mjs")).href);

// Class names live in double-quoted strings in templ, Go and JS sources.
// Tailwind ignores every token that is not one of its utilities.
const candidates = new Set();
for (const source of sources) {
	for (const [, text] of readFileSync(source, "utf8").matchAll(/"([^"\n]*)"/g)) {
		for (const token of text.split(/\s+/)) {
			if (token) {
				candidates.add(token);
			}
		}
	}
}

const compiler = await compile('@import "tailwindcss";', {
	base: root,
	loadStylesheet: async (id, base) => {
		const path = id === "tailwindcss" ? join(root, "index.css") : resolve(base, id);
		return { path, base: dirname(path), content: readFileSync(path, "utf8") };
	},
});
writeFileSync(out, compiler.build([...candidates].sort()));
