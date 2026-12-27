module.exports = {
  root: true,
  env: {
    browser: true,
    es2020: true,
    node: true,
  },
  extends: [
    'eslint:recommended',
    'plugin:@typescript-eslint/recommended',
    'plugin:react-hooks/recommended',
  ],
  ignorePatterns: ['dist', 'node_modules', '.eslintrc.cjs'],
  parser: '@typescript-eslint/parser',
  parserOptions: {
    ecmaVersion: 'latest',
    sourceType: 'module',
  },
  plugins: ['react-refresh'],
  rules: {
    '@typescript-eslint/no-explicit-any': 'error',
    'react-refresh/only-export-components': 'off',
    'no-restricted-imports': [
      'error',
      {
        paths: [
          {
            name: 'react-router-dom',
            importNames: ['Link', 'NavLink', 'Navigate', 'useNavigate'],
            message:
              '禁止直接使用 react-router-dom 的裸 Link / NavLink / Navigate / useNavigate（嵌入模式下会丢失 /contract 前缀）；请改用 ModuleLink (src/components/ModuleLink) 或 useModuleNavigate (src/hooks/useModulePath)。',
          },
        ],
      },
    ],
  },
  overrides: [
    {
      files: [
        'src/App.tsx',
        'src/routes/legacyRedirects.tsx',
        'src/hooks/useModulePath.ts',
        'src/components/ModuleLink.tsx',
        'src/**/__tests__/**',
        'src/**/*.test.ts',
        'src/**/*.test.tsx',
      ],
      rules: {
        'no-restricted-imports': 'off',
      },
    },
  ],
};
