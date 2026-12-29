import { useEffect } from 'preact/hooks';
import { api, type Client } from '../api/client';
import { pageTitle } from '../brand/theme';
import { useDVR } from '../components/Record';
import { LiveTVTabs, PageTitle } from '../components/ui';
import { ChannelList } from '../components/ChannelList';
import { HomeRows } from './Home';

export function Channels({ client = api }: { client?: Client }) {
  const dvr = useDVR(client);
  useEffect(() => { document.title = pageTitle('Channels'); }, []);
  return <div class="live-page">
    <header class="live-head">
      <PageTitle>Live TV</PageTitle>
      <LiveTVTabs at="channels" recordings={!!dvr?.enabled} />
    </header>
    <HomeRows include={['channels']} client={client} />
    <h2>All channels</h2>
    <ChannelList client={client} />
  </div>;
}
