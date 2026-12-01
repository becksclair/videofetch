import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import '@/styles.css';
import { OptionsApp } from './OptionsApp';

const rootElement = document.getElementById('root');
if (!rootElement) {
  throw new Error('missing_root_element');
}

createRoot(rootElement).render(
  <StrictMode>
    <OptionsApp />
  </StrictMode>
);
