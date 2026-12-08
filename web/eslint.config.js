import js from "@eslint/js";
import tseslint from "typescript-eslint";
import reactHooks from "eslint-plugin-react-hooks";
import reactRefresh from "eslint-plugin-react-refresh";
import jsxA11y from "eslint-plugin-jsx-a11y";
import sonarjs from "eslint-plugin-sonarjs";
import globals from "globals";

export default tseslint.config(
  { ignores: ["dist", "node_modules"] },
  {
    files: ["**/*.{ts,tsx}"],
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    languageOptions: {
      ecmaVersion: 2022,
      globals: globals.browser,
      // Type-aware linting: lets the TS rules see real types, which is the
      // closest TS has to a linter like staticcheck/phpstan. Uses the existing
      // tsconfig.json (projectService picks it up; vite.config.ts is allowed
      // through because no tsconfig include covers it).
      parserOptions: {
        projectService: {
          allowDefaultProject: ["*.config.ts"],
        },
        tsconfigRootDir: import.meta.dirname,
      },
    },
    plugins: {
      "react-hooks": reactHooks,
      "react-refresh": reactRefresh,
      "jsx-a11y": jsxA11y,
      sonarjs,
    },
    rules: {
      ...reactHooks.configs.recommended.rules,
      // react-hooks v7 ships compiler-era rules that are advisory here: this app
      // deliberately uses refs and synchronous setState-in-effect (optimistic UI,
      // key reconciliation, useLatest). Keep them visible, not fatal.
      "react-hooks/set-state-in-effect": "warn",
      "react-hooks/refs": "warn",
      // State providers legitimately export hooks alongside their component.
      "react-refresh/only-export-components": "off",
      ...jsxA11y.configs.recommended.rules,

      // Function/class size and complexity. Errors: the backlog is cleared, so a
      // new god-function or deep nesting fails lint outright. Lower the numbers
      // as the code shrinks; never baseline a new exception away.
      complexity: ["error", 20],
      "sonarjs/cognitive-complexity": ["error", 15],
      "max-lines-per-function": ["error", { max: 120, skipBlankLines: true, skipComments: true }],
      "max-statements": ["error", 60],
      "max-depth": ["error", 4],
      "max-nested-callbacks": ["error", 4],
      "max-params": ["error", 5],
      "max-lines": ["error", { max: 400, skipBlankLines: true, skipComments: true }],
      "max-classes-per-file": ["error", 1],
      "sonarjs/no-identical-functions": "error",

      // General tidiness: small, mostly autofixable rules that keep the code
      // uniform and stop obvious mistakes creeping back in.
      eqeqeq: ["error", "smart"],
      "no-var": "error",
      "prefer-const": "error",
      "object-shorthand": ["error", "properties"],
      "prefer-template": "error",
      "no-else-return": ["error", { allowElseIf: false }],
      "no-lonely-if": "error",
      "no-duplicate-imports": ["error", { allowSeparateTypeImports: true }],
      "no-console": ["error", { allow: ["warn", "error"] }],
      "no-debugger": "error",

      // TypeScript hygiene.
      "@typescript-eslint/consistent-type-imports": [
        "error",
        { prefer: "type-imports", fixStyle: "inline-type-imports" },
      ],
      "@typescript-eslint/no-explicit-any": "error",
      "@typescript-eslint/no-non-null-assertion": "error",
      "@typescript-eslint/prefer-optional-chain": "error",
      // `||` is deliberate for empty-string/number/boolean fallbacks (e.g. an
      // unset name showing a placeholder); only flag object/array fallbacks.
      "@typescript-eslint/prefer-nullish-coalescing": ["error", { ignorePrimitives: true }],

      // Type-aware correctness rules (the staticcheck/phpstan analogue). These
      // catch real bugs the plain type-check misses.
      "@typescript-eslint/no-floating-promises": "error",
      "@typescript-eslint/no-misused-promises": "error",
      "@typescript-eslint/await-thenable": "error",
      "@typescript-eslint/require-await": "error",
      "@typescript-eslint/switch-exhaustiveness-check": "error",
      "@typescript-eslint/no-unnecessary-condition": "error",
      "@typescript-eslint/restrict-template-expressions": ["error", { allowNumber: true }],

      // More SonarJS clean-code rules (redundancy and dead constructs).
      "sonarjs/no-identical-expressions": "error",
      "sonarjs/no-collapsible-if": "error",
      "sonarjs/no-inverted-boolean-check": "error",
      "sonarjs/no-redundant-jump": "error",
      "sonarjs/no-useless-catch": "error",
      "sonarjs/no-small-switch": "error",
      "sonarjs/no-unused-collection": "error",
      "sonarjs/no-nested-template-literals": "error",
      "sonarjs/prefer-immediate-return": "error",
      "sonarjs/no-duplicate-string": ["error", { threshold: 5 }],
    },
  },
  {
    // client.ts is the single snake_case → camelCase mapping surface (see
    // AGENTS.md); its length is the breadth of the API, not accidental growth.
    // The other size rules stay on.
    files: ["src/api/client.ts"],
    rules: {
      "max-lines": "off",
    },
  },
  {
    // Tests are allowed to be long and repeat literal strings (names, fixtures).
    files: ["**/*.test.{ts,tsx}", "**/*.spec.{ts,tsx}"],
    rules: {
      "max-lines-per-function": "off",
      "sonarjs/no-duplicate-string": "off",
      "sonarjs/no-identical-functions": "off",
    },
  },
);
