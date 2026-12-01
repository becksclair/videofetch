import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import '@/styles.css';
import { SidepanelApp } from './SidepanelApp';

const rootElement = document.getElementById('root');
if (!rootElement) {
  throw new Error('missing_root_element');
}

createRoot(rootElement).render(
  <StrictMode>
    <SidepanelApp />
  </StrictMode>
);
