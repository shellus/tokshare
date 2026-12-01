import React from 'react';
import ReactDOM from 'react-dom/client';
import { MantineProvider } from '@mantine/core';
import '@mantine/core/styles.css';
import './styles/tokens.css';
import { appTheme } from './styles/theme';
import App from './App';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <MantineProvider theme={appTheme} defaultColorScheme="auto">
      <App />
    </MantineProvider>
  </React.StrictMode>,
);
