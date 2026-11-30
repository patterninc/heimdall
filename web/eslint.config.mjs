import { defineConfig } from 'eslint/config'
import nextCoreWebVitals from 'eslint-config-next/core-web-vitals'
import nextTypescript from 'eslint-config-next/typescript'

const MAX_COMPLEXITY = 41

const MODULES_IMPORT_MESSAGE =
  'components/ and common/ are shared code and must not import from modules/. Move the shared part to components/ or common/.'

export default defineConfig([
  {
    extends: [...nextCoreWebVitals, ...nextTypescript],
  },
  {
    rules: {
      complexity: ['error', MAX_COMPLEXITY],
    },
  },
  {
    files: ['src/components/**', 'src/common/**'],
    rules: {
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            {
              group: ['@/modules', '@/modules/*'],
              message: MODULES_IMPORT_MESSAGE,
            },
            {
              regex: '^(\\.\\./)+modules(/|$)',
              message: MODULES_IMPORT_MESSAGE,
            },
          ],
        },
      ],
    },
  },
])
