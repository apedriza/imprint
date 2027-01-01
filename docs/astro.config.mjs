import starlight from '@astrojs/starlight';
import { defineConfig } from 'astro/config';

export default defineConfig({
  site: 'https://apedriza.github.io',
  base: '/imprint',
  trailingSlash: 'always',
  integrations: [
    starlight({
      title: 'Imprint',
      logo: { src: './src/assets/logo.webp', alt: '', replacesTitle: true },
      favicon: '/favicon.png',
      social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/apedriza/imprint' }],
      editLink: { baseUrl: 'https://github.com/apedriza/imprint/edit/main/docs/' },
      sidebar: [
        { label: 'Start here', items: ['quickstart', 'how-it-works', 'limitations'] },
        { label: 'Guides', items: ['machineimage', 'distributions', 'operating-systems', 'cluster-api'] },
        { label: 'Reference', items: ['api-reference'] },
        { label: 'Development', items: ['development', 'local-testing'] },
      ],
    }),
  ],
});
