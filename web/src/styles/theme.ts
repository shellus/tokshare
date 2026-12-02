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

const inputLabelStyles = {
  label: {
    fontSize: '14px',
    fontWeight: 500,
    marginBottom: '5px',
    color: 'var(--text-primary)',
  },
  description: {
    fontSize: '13px',
    color: 'var(--text-muted)',
    marginBottom: '6px',
  },
  input: {
    fontSize: '14px',
  },
};

export const appTheme = createTheme({
  primaryColor: 'instrumentTeal',
  primaryShade: { light: 6, dark: 5 },
  colors: {
    instrumentTeal,
  },
  fontFamily:
    "'Inter', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei UI', -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif",
  fontFamilyMonospace:
    "'JetBrains Mono', 'Cascadia Mono', 'SFMono-Regular', ui-monospace, Consolas, monospace",
  fontSizes: {
    xs: '13px',
    sm: '14px',
    md: '15px',
    lg: '17px',
    xl: '20px',
  },
  defaultRadius: 'sm',
  radius: {
    xs: '4px',
    sm: '6px',
    md: '10px',
    lg: '14px',
    xl: '18px',
  },
  shadows: {
    xs: '0 1px 2px rgba(15, 23, 42, 0.05)',
    sm: '0 2px 8px rgba(15, 23, 42, 0.08)',
    md: '0 6px 20px rgba(15, 23, 42, 0.12)',
    lg: '0 10px 28px rgba(15, 23, 42, 0.16)',
    xl: '0 16px 36px rgba(15, 23, 42, 0.2)',
  },
  components: {
    Button: {
      defaultProps: {
        size: 'sm',
      },
      styles: {
        root: {
          fontWeight: 500,
        },
      },
    },
    ActionIcon: {
      defaultProps: {
        size: 'md',
      },
    },
    TextInput: {
      defaultProps: {
        size: 'sm',
      },
      styles: inputLabelStyles,
    },
    PasswordInput: {
      defaultProps: {
        size: 'sm',
      },
      styles: inputLabelStyles,
    },
    NumberInput: {
      defaultProps: {
        size: 'sm',
      },
      styles: inputLabelStyles,
    },
    Select: {
      defaultProps: {
        size: 'sm',
      },
      styles: inputLabelStyles,
    },
    MultiSelect: {
      defaultProps: {
        size: 'sm',
      },
      styles: inputLabelStyles,
    },
    SegmentedControl: {
      defaultProps: {
        size: 'sm',
      },
    },
    Switch: {
      defaultProps: {
        size: 'sm',
      },
      styles: {
        label: {
          fontSize: '14px',
        },
      },
    },
    Checkbox: {
      defaultProps: {
        size: 'sm',
      },
      styles: {
        label: {
          fontSize: '14px',
          lineHeight: 1.45,
        },
      },
    },
    Pagination: {
      defaultProps: {
        size: 'sm',
      },
    },
    Modal: {
      defaultProps: {
        centered: true,
        radius: 'md',
        padding: 'lg',
        overlayProps: { opacity: 0.45, blur: 2 },
      },
      styles: {
        title: {
          fontSize: '17px',
          fontWeight: 600,
        },
      },
    },
    Drawer: {
      defaultProps: {
        padding: 'md',
        overlayProps: { opacity: 0.4, blur: 2 },
      },
      styles: {
        title: {
          fontSize: '17px',
          fontWeight: 600,
        },
      },
    },
  },
});
