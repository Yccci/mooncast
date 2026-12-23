import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import './index.css';
import App from './App';
import { DanmakuProofPlayer } from './danmaku/DanmakuProofPlayer';

const proofDanmaku = new URLSearchParams(window.location.search).get('proof') === 'danmaku';

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    {proofDanmaku ? <DanmakuProofPlayer /> : <App />}
  </StrictMode>
);
