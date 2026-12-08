<?php

declare(strict_types=1);

namespace App\Tests\Functional;

use App\Tests\Support\StubCoreApi;
use Symfony\Bundle\FrameworkBundle\KernelBrowser;
use Symfony\Bundle\FrameworkBundle\Test\WebTestCase;

final class ResourceSecurityTest extends WebTestCase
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
    }

    public function testSiteCreateWithoutCsrfTokenIsForbidden(): void
    {
        StubCoreApi::$calls = [];
        $this->client->request('POST', '/r/sites/new', ['domain' => 'example.com']);

        self::assertResponseStatusCodeSame(403);
        self::assertSame([], StubCoreApi::$calls, 'No core call may happen before the CSRF check');
    }

    public function testSettingsPanelDomainIsPatchedToCore(): void
    {
        StubCoreApi::$responses['/api/v1/system/config'] = [
            'panel_domain' => 'panel.example.com',
            'api_remote' => false,
        ];
        $this->client->request('GET', '/settings');
        self::assertResponseIsSuccessful();

        $token = $this->client->getCrawler()->filter('input[name="_token"]')->attr('value');
        self::assertNotEmpty($token);
        StubCoreApi::$calls = [];
        $this->client->request('POST', '/settings', [
            '_token' => $token,
            'panel_domain' => 'panel.example.org',
        ]);
        self::assertResponseRedirects();

        $patch = null;
        foreach (StubCoreApi::$calls as $call) {
            if ('PATCH' === $call['method'] && '/api/v1/system/config' === $call['path']) {
                $patch = $call['body'];
            }
        }
        self::assertSame(['key' => 'panel.domain', 'value' => 'panel.example.org'], $patch);
    }
}
