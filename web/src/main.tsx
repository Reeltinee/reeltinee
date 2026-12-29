// First, so the old keys move before any module reads storage.
import './lib/adoptLegacyStorage';
import { render } from 'preact';
import { installCardTitles } from './components/CardTitle';
import { installFocus } from './lib/focus';
import { Join, takeInvitation } from './pages/Join';
import { App } from './App';
import { applyTheme, storedTheme } from './brand/theme';
import './index.css';
import './tiles.css';
import { installTitlePrefetch } from './lib/prefetch';
import { installLogCapture } from './lib/sendLog';
import { prepareNewPlayer } from './lib/webgpu';

applyTheme(storedTheme());
installFocus();
const root = document.getElementById('app')!;
if (location.pathname === '/join') {
  render(<Join token={takeInvitation()} />, root);
} else {
  installLogCapture();
  installCardTitles();
  render(<App />, root);
  installTitlePrefetch();
  prepareNewPlayer();
}
