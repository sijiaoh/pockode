import { vitestRuntimeOptions } from "@pockode/shared/vitest";
import react from "@vitejs/plugin-react";
import { configDefaults, defineConfig } from "vitest/config";
import { diffHighlighterAlias } from "./vite.alias.ts";
import { BROWSER_TEST_FILES } from "./vitest.files.ts";

export default defineConfig({
	...diffHighlighterAlias,
	plugins: [react()],
	define: {
		__APP_VERSION__: JSON.stringify("test"),
	},
	test: {
		...vitestRuntimeOptions,
		environment: "jsdom",
		setupFiles: ["./vitest.setup.ts", "./src/test/setup.ts"],
		include: ["src/**/*.test.{ts,tsx}", "tests/**/*.test.ts"],
		exclude: [...configDefaults.exclude, BROWSER_TEST_FILES],
		// Node would load the diff library itself, and its import of
		// `@git-diff-view/lowlight` would never see the alias.
		server: { deps: { inline: [/@git-diff-view\//] } },
		// Hand a default import of a CommonJS dependency the whole
		// `module.exports`, as Node and Vite 8 do in dev and build. Vitest's
		// own interop unwraps an `__esModule` package's `.default` instead, so
		// a default import the app breaks on (an object rendered as a
		// component: React error #130) would pass here. With the test
		// environment matching the bundle, a component test catches it.
		deps: { interopDefault: false },
	},
});
