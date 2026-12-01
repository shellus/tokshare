import { createTheme, MantineColorsTuple } from '@mantine/core';

const instrumentTeal: MantineColorsTuple = [
  '#e6f7f5',
  '#ccece8',
  '#99dad2',
  '#66c7bc',
  '#33b5a6',
  '#149d8f',
  '#0f766e',
  '#0c605a',
  '#094944',
  '#063330',
];

export const appTheme = createTheme({
  primaryColor: 'instrumentTeal',
  primaryShade: { light: 6, dark: 6 },
  colors: {
    instrumentTeal,
  },
  fontFamily:
    "'Inter', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei UI', -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif",
  fontFamilyMonospace:
    "'JetBrains Mono', 'Cascadia Mono', 'SFMono-Regular', ui-monospace, Consolas, monospace",
  defaultRadius: 'sm',
  radius: {
    xs: '3px',
    sm: '5px',
    md: '6px',
    lg: '8px',
    xl: '10px',
  },
  shadows: {
    xs: '0 1px 2px rgba(0, 0, 0, 0.05)',
    sm: '0 2px 6px rgba(0, 0, 0, 0.08)',
    md: '0 4px 14px rgba(0, 0, 0, 0.12)',
    lg: '0 8px 24px rgba(0, 0, 0, 0.16)',
    xl: '0 12px 32px rgba(0, 0, 0, 0.2)',
  },
  components: {
    Button: {
      defaultProps: {
        size: 'xs',
      },
      styles: {
        root: {
          fontWeight: 500,
        },
      },
    },
    TextInput: {
      defaultProps: {
        size: 'xs',
      },
    },
    PasswordInput: {
      defaultProps: {
        size: 'xs',
      },
    },
    NumberInput: {
      defaultProps: {
        size: 'xs',
      },
    },
    Select: {
      defaultProps: {
        size: 'xs',
      },
    },
    MultiSelect: {
      defaultProps: {
        size: 'xs',
      },
    },
    Modal: {
      defaultProps: {
        centered: true,
        overlayProps: { opacity: 0.45, blur: 0 },
      },
    },
  },
});
