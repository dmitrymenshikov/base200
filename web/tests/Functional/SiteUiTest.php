<?php

declare(strict_types=1);

namespace App\Tests\Functional;

use App\Tests\Support\StubCoreApi;
use Symfony\Bundle\FrameworkBundle\KernelBrowser;
use Symfony\Bundle\FrameworkBundle\Test\WebTestCase;

final class SiteUiTest extends WebTestCase
{
    private KernelBrowser $client;
    private StubCoreApi $core;

    protected function setUp(): void
    {
        parent::setUp();
        $this->client = static::createClient();
        $core = static::getContainer()->get('App\\Core\\CoreApi');
        self::assertInstanceOf(StubCoreApi::class, $core);
        $this->core = $core;
        $this->client->request('POST', '/login', ['username' => 'admin', 'password' => 'secret']);
        self::assertResponseRedirects();
        $this->stubData();
    }

    private function stubData(): void
    {
        $site = [
            'id' => 1, 'domain' => 'demo.local', 'aliases' => ['www.demo.local'],
            'root' => '/var/www/demo', 'public_root' => '/var/www/demo/public',
            'owner_home' => '/home/b2u-demo', 'owner_ids' => [1], 'database_ids' => [2],
            'php_version' => '8.4', 'preset_key' => 'symfony7', 'custom_index' => 'index.php',
            'is_active' => true, 'https_enabled' => false, 'https_redirect' => false,
            'http2' => true, 'created_at' => '2026-11-27T00:00:00Z', 'updated_at' => '2026-11-27T00:00:00Z',
        ];
        // More specific fragments must come first: StubCoreApi uses substring
        // matching and "/api/v1/sites" would otherwise swallow every subpath.
        StubCoreApi::$responses = [
            '/api/v1/sites/1/databases' => [2],
            '/api/v1/sites/1/features' => [['feature' => 'gzip', 'enabled' => true, 'settings' => []]],
            '/api/v1/sites/1/redirects' => [],
            '/api/v1/sites/1/basic-auth' => [],
            '/api/v1/sites/1/workers' => [],
            '/api/v1/sites/1/usage' => ['site_bytes' => 1024, 'total_bytes' => 2048],
            '/api/v1/sites/1' => $site,
            '/api/v1/sites' => [$site],
            '/api/v1/users' => [['id' => 1, 'username' => 'alice']],
            '/api/v1/databases' => [['id' => 2, 'name' => 'demo_db', 'engine' => 'mysql']],
            '/api/v1/backend' => [],
            '/api/v1/php/versions' => [['version' => '8.4', 'status' => 'active', 'installed' => true]],
            '/api/v1/presets' => [['key' => 'symfony7', 'name' => 'Symfony 7', 'category' => 'php']],
            '/api/v1/ssl/certificates' => [],
            '/api/v1/services/connections' => [],
            '/api/v1/backups/policies' => [['id' => 3, 'site_ids' => [1]]],
            '/api/v1/backups' => [['id' => 9, 'policy_id' => 3, 'name' => 'nightly', 'status' => 'done', 'size_bytes' => 1024, 'created_at' => '2026-11-27T00:00:00Z']],
        ];
    }

    public function testSitesAreTilesWithoutFilterTabs(): void
    {
        $this->client->request('GET', '/r/sites');
        self::assertResponseIsSuccessful();
        self::assertSelectorExists('.site-tile');
        self::assertSelectorTextContains('.site-tile__domain', 'demo.local');
        self::assertSelectorNotExists('table.tbl');
        self::assertSelectorNotExists('.tab');
        self::assertSelectorExists('dialog#confirm-dialog');
    }

    public function testBreadcrumbsLiveUnderTheHeader(): void
    {
        $this->client->request('GET', '/');
        self::assertResponseIsSuccessful();
        self::assertSelectorExists('.adm__breadcrumbs .adm__crumb');
        self::assertSelectorNotExists('header.adm__topbar .adm__crumb');
        self::assertSelectorNotExists('footer .adm__crumb');
        $html = (string) $this->client->getResponse()->getContent();
        $headerEnd = strpos($html, '</header>');
        $crumbs = strpos($html, 'class="adm__breadcrumbs"');
        $mainStart = strpos($html, '<main');
        self::assertNotFalse($headerEnd);
        self::assertNotFalse($crumbs);
        self::assertNotFalse($mainStart);
        self::assertGreaterThan($headerEnd, $crumbs, 'breadcrumbs must sit below the header');
        self::assertLessThan($mainStart, $crumbs, 'breadcrumbs must sit above the page content');
    }

    public function testSiteListLoadsDiskSizesLazily(): void
    {
        StubCoreApi::$calls = [];
        $this->client->request('GET', '/r/sites');
        self::assertResponseIsSuccessful();
        foreach (StubCoreApi::$calls as $call) {
            self::assertStringNotContainsString('/usage', $call['path'], 'the list must not measure disk synchronously');
        }
        self::assertSelectorExists('[data-site-size][data-site-size-url="/r/sites/1/usage-size"]');

        $this->client->request('GET', '/r/sites/1/usage-size');
        self::assertResponseIsSuccessful();
        $payload = json_decode((string) $this->client->getResponse()->getContent(), true);
        self::assertSame(2048, $payload['bytes'] ?? null);
    }

    public function testOwnerIsASingleRequiredSelect(): void
    {
        $this->client->request('GET', '/r/sites/new');
        self::assertResponseIsSuccessful();
        $html = (string) $this->client->getResponse()->getContent();
        self::assertStringContainsString('id="f-owner_ids" name="owner_ids" required', $html);
        self::assertStringNotContainsString('name="owner_ids[]"', $html);
    }

    public function testEolPhpVersionIsMarkedAndNeedsConfirmation(): void
    {
        StubCoreApi::$responses['/api/v1/php/versions'] = [
            ['version' => '8.4', 'status' => 'active', 'installed' => true],
            ['version' => '7.4', 'status' => 'eol', 'installed' => true],
        ];
        $this->client->request('GET', '/r/sites/new');
        self::assertResponseIsSuccessful();
        $html = (string) $this->client->getResponse()->getContent();
        self::assertStringContainsString('data-eol="1"', $html);
        self::assertStringContainsString('7.4 — EOL', $html);
        self::assertStringContainsString('data-eol-confirm hidden', $html);
        self::assertStringContainsString('EOL — версия, у которой закончилась поддержка', $html);
    }

    public function testSslIssueUsesDialogAndOffersPanelDomain(): void
    {
        StubCoreApi::$responses['/api/v1/system/config'] = ['panel_domain' => 'panel.demo.local'];
        $this->client->request('GET', '/r/ssl');
        self::assertResponseIsSuccessful();
        self::assertSelectorExists('dialog#ssl-issue-dialog');
        self::assertSelectorExists('#ssl-issue-dialog input[data-ssl-issue-search]');
        self::assertSelectorExists('#ssl-issue-dialog input[name="site_id"][value="1"]');
        self::assertSelectorNotExists('.adm__page-actions select[name="site_id"]');
        $panel = $this->client->getCrawler()->filter('#ssl-issue-dialog input[name="site_id"][value="panel"]');
        self::assertCount(1, $panel);
        self::assertNull($panel->attr('disabled'));
        self::assertStringContainsString('Домен панели: panel.demo.local', (string) $this->client->getResponse()->getContent());
    }

    public function testSslIssueSortsUncertifiedFirstAndSitesNewestFirst(): void
    {
        StubCoreApi::$responses['/api/v1/system/config'] = ['panel_domain' => 'panel.demo.local'];
        StubCoreApi::$responses['/api/v1/sites'] = [
            ['id' => 1, 'domain' => 'old.local', 'created_at' => '2025-01-01T00:00:00Z'],
            ['id' => 2, 'domain' => 'new.local', 'created_at' => '2026-01-01T00:00:00Z'],
            ['id' => 3, 'domain' => 'certified.local', 'created_at' => '2026-06-01T00:00:00Z'],
        ];
        StubCoreApi::$responses['/api/v1/ssl/certificates'] = [
            ['id' => 9, 'site_id' => 3, 'status' => 'active', 'domains' => ['certified.local']],
        ];
        $this->client->request('GET', '/r/ssl');
        self::assertResponseIsSuccessful();
        $values = $this->client->getCrawler()
            ->filter('#ssl-issue-dialog input[name="site_id"]')
            ->each(static fn ($node): string => (string) $node->attr('value'));
        self::assertSame(['panel', '2', '1', '3'], $values);
    }

    public function testSiteDetailShowsRelatedData(): void
    {
        $this->client->request('GET', '/r/sites/1');
        self::assertResponseIsSuccessful();
        self::assertSelectorTextContains('h1.adm__page-title', 'demo.local');
        $html = (string) $this->client->getResponse()->getContent();
        self::assertStringContainsString('Базы данных', $html);
        self::assertSelectorTextContains('body', 'demo_db');
        self::assertSelectorTextContains('body', 'Архивов');
        self::assertSelectorTextContains('body', 'Настройки сайта');
        self::assertSelectorTextContains('body', 'Перенаправления');
        self::assertStringContainsString('/r/sites/1/settings/ssl', $html);
        self::assertStringContainsString('/r/sites/1/settings/compression', $html);
        self::assertStringNotContainsString('>Применить</button>', $html);
        // Site cards are links, not inline forms; DB binding lives in a dialog.
        self::assertStringNotContainsString('name="features[gzip]"', $html);
        self::assertSelectorExists('#site-databases-dialog');
        self::assertSelectorExists('[data-site-databases-open]');
        self::assertCount(1, $this->client->getCrawler()->filter('#site-databases-dialog input[name="db_ids[]"][value="2"][checked]'));
        self::assertStringContainsString('/r/sites/1/databases', $html);
        self::assertStringContainsString('/r/databases', $html);
    }

    public function testNewSiteIsActiveAndUserQuotasDefaultToOne(): void
    {
        $this->client->request('GET', '/r/sites/new');
        self::assertResponseIsSuccessful();
        self::assertCount(1, $this->client->getCrawler()->filter('input#f-is_active[checked]'));

        $this->client->request('GET', '/r/users/new');
        self::assertResponseIsSuccessful();
        foreach (['limit_sites', 'limit_databases', 'limit_sftp'] as $field) {
            self::assertSame('1', $this->client->getCrawler()->filter('#f-'.$field)->attr('value'));
        }
    }

    public function testEachFeatureHasItsOwnSettingsPage(): void
    {
        $this->client->request('GET', '/r/sites/1/settings');
        self::assertResponseRedirects('/r/sites/1/settings/main');

        $this->client->request('GET', '/r/sites/1/settings/security');
        self::assertResponseIsSuccessful();
        $html = (string) $this->client->getResponse()->getContent();
        self::assertStringContainsString('name="features[ip_whitelist]"', $html);
        self::assertStringContainsString('name="features[rate_limit]"', $html);
        self::assertStringNotContainsString('name="features[gzip]"', $html);

        $this->client->request('GET', '/r/sites/1/settings/compression');
        self::assertResponseIsSuccessful();
        $html = (string) $this->client->getResponse()->getContent();
        self::assertStringContainsString('name="compression"', $html);
        self::assertStringContainsString('Сжатие ответов', $html);
        self::assertStringNotContainsString('name="features[gzip]"', $html);

        $this->client->request('GET', '/r/sites/1/settings/cache');
        self::assertResponseIsSuccessful();
        self::assertSelectorExists('select[name="expires"]');

        $this->client->request('GET', '/r/sites/1/settings/php');
        self::assertResponseIsSuccessful();
        self::assertSelectorExists('select#f-php_version[name="php_version"]');

        $this->client->request('GET', '/r/sites/1/settings/ssl');
        self::assertResponseIsSuccessful();
        self::assertSelectorExists('input[name="https_redirect"]');

        foreach (['main', 'redirects', 'errors', 'basic-auth', 'workers', 'connections', 'sftp'] as $tab) {
            $this->client->request('GET', '/r/sites/1/settings/'.$tab);
            self::assertResponseIsSuccessful();
        }
    }

    public function testCompressionAndCacheSaveAsSeparateFeatures(): void
    {
        $this->client->request('GET', '/r/sites/1/settings/compression');
        $token = $this->client->getCrawler()->filter('input[name="_token"]')->attr('value');
        self::assertNotEmpty($token);

        StubCoreApi::$calls = [];
        $this->client->request('POST', '/r/sites/1/settings/compression', [
            '_token' => $token,
            'compression' => '1',
        ]);
        self::assertResponseRedirects();

        $put = $this->lastFeaturesPut();
        self::assertArrayHasKey('gzip', $put['features']);
        self::assertSame('1', $put['features']['gzip']['enabled']);
        self::assertSame('6', $put['features']['gzip']['level']);
        self::assertSame('256', $put['features']['gzip']['min_length']);

        $this->client->request('GET', '/r/sites/1/settings/cache');
        $token = $this->client->getCrawler()->filter('input[name="_token"]')->attr('value');
        StubCoreApi::$calls = [];
        $this->client->request('POST', '/r/sites/1/settings/cache', [
            '_token' => $token,
            'cache' => '1',
            'expires' => '7d',
        ]);
        self::assertResponseRedirects();

        $put = $this->lastFeaturesPut();
        self::assertSame(['cache'], array_keys($put['features']));
        self::assertSame('1', $put['features']['cache']['enabled']);
        self::assertSame('7d', $put['features']['cache']['expires']);
    }

    /** @return array<string, mixed> */
    private function lastFeaturesPut(): array
    {
        $put = null;
        foreach (StubCoreApi::$calls as $call) {
            if ('PUT' === $call['method'] && '/api/v1/sites/1/features' === $call['path']) {
                $put = $call['body'];
            }
        }
        self::assertNotNull($put, 'features must be saved through the core API');

        return $put;
    }

    public function testSavingFeaturesDoesNotSendBasicAuthPassword(): void
    {
        StubCoreApi::$responses['/api/v1/sites/1/features'] = [
            ['feature' => 'basic_auth', 'enabled' => true, 'settings' => ['enabled' => '1', 'user' => 'editor', 'password' => 'secret123']],
        ];
        $this->client->request('GET', '/r/sites/1');
        $token = $this->client->getCrawler()->filter('input[name="_token"]')->attr('value');
        self::assertNotEmpty($token);

        StubCoreApi::$calls = [];
        $this->client->request('POST', '/r/features/1/save', [
            '_token' => $token,
            'site' => 1,
            'features' => ['gzip' => '1', 'basic_auth' => '1'],
            'settings' => ['basic_auth' => ['user' => 'editor', 'password' => 'secret123']],
        ]);
        self::assertResponseRedirects();

        $put = null;
        foreach (StubCoreApi::$calls as $call) {
            if ('PUT' === $call['method'] && '/api/v1/sites/1/features' === $call['path']) {
                $put = $call['body'];
            }
        }
        self::assertNotNull($put);
        self::assertArrayNotHasKey('password', $put['features']['basic_auth']);
        self::assertArrayNotHasKey('user', $put['features']['basic_auth']);
        self::assertSame('1', $put['features']['gzip']['enabled']);
    }

    public function testMaintenanceSwitchDoesNotResetOtherFeatures(): void
    {
        StubCoreApi::$responses['/api/v1/sites/1/features'] = [
            ['feature' => 'gzip', 'enabled' => true, 'settings' => ['enabled' => '1', 'level' => '9']],
            ['feature' => 'maintenance', 'enabled' => false, 'settings' => ['enabled' => '0']],
        ];
        $this->client->request('GET', '/r/sites/1');
        $token = $this->client->getCrawler()->filter('input[name="_token"]')->attr('value');

        StubCoreApi::$calls = [];
        $this->client->request('POST', '/r/features/1/save', [
            '_token' => $token,
            'site' => 1,
            'features' => ['maintenance' => '1'],
        ]);
        self::assertResponseRedirects();

        $put = null;
        foreach (StubCoreApi::$calls as $call) {
            if ('PUT' === $call['method'] && '/api/v1/sites/1/features' === $call['path']) {
                $put = $call['body'];
            }
        }
        self::assertNotNull($put);
        self::assertSame('1', $put['features']['maintenance']['enabled']);
        self::assertArrayNotHasKey('gzip', $put['features'], 'a partial save must not disable unrelated features');
    }

    public function testDashboardOffersConfirmedServerReboot(): void
    {
        $this->client->request('GET', '/');
        self::assertResponseIsSuccessful();
        self::assertSelectorTextContains('button.dash__reboot', 'Перезагрузить сервер');
        self::assertSelectorExists('form[action="/dashboard/reboot"][data-confirm]');
        $token = $this->client->getCrawler()
            ->filter('form[action="/dashboard/reboot"] input[name="_token"]')
            ->attr('value');
        self::assertNotEmpty($token);

        StubCoreApi::$responses['/api/v1/system/reboot'] = [
            'status' => 'rebooting', 'enabled' => ['php8.4-fpm'], 'warnings' => [],
        ];
        StubCoreApi::$calls = [];
        $this->client->request('POST', '/dashboard/reboot', ['_token' => $token]);
        self::assertResponseIsSuccessful();
        self::assertSelectorTextContains('h1.adm__page-title', 'Перезагрузка сервера');
        self::assertSelectorExists('[data-reboot-check]');

        $rebootCall = null;
        foreach (StubCoreApi::$calls as $call) {
            if ('POST' === $call['method'] && '/api/v1/system/reboot' === $call['path']) {
                $rebootCall = $call;
            }
        }
        self::assertNotNull($rebootCall, 'reboot must go through the core API');
    }

    public function testRebootCheckReportsModuleStates(): void
    {
        StubCoreApi::$responses['/api/v1/system/boot-check'] = [
            'ok' => false,
            'units' => [
                ['unit' => 'base200d', 'enabled' => 'enabled', 'active' => 'active', 'ok' => true],
                ['unit' => 'nginx', 'enabled' => 'enabled', 'active' => 'unknown', 'ok' => false],
            ],
        ];
        $this->client->request('GET', '/dashboard/reboot/check');
        self::assertResponseIsSuccessful();
        $data = json_decode((string) $this->client->getResponse()->getContent(), true, 512, JSON_THROW_ON_ERROR);
        self::assertFalse($data['ok']);
        self::assertSame('nginx', $data['units'][1]['unit']);
    }
}
