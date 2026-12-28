<?php

declare(strict_types=1);

namespace App\Tests\Functional;

use App\Tests\Support\StubCoreApi;
use Symfony\Bundle\FrameworkBundle\KernelBrowser;
use Symfony\Bundle\FrameworkBundle\Test\WebTestCase;

final class PanelSecurityTest extends WebTestCase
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
    }

    public function testLoginIsOneStepAndGoesStraightToDashboard(): void
    {
        $this->client->request('POST', '/login', [
            'username' => 'admin',
            'password' => 'secret',
        ]);

        self::assertResponseRedirects();
        $location = (string) $this->client->getResponse()->headers->get('Location');
        self::assertStringNotContainsString('2fa', $location);
        self::assertStringEndsWith('/', $location);

        $this->client->followRedirect();
        self::assertResponseIsSuccessful();
    }

    public function testTwoFactorRouteNoLongerExists(): void
    {
        $this->client->request('POST', '/login', ['username' => 'admin', 'password' => 'secret']);
        $this->client->followRedirect();

        $this->client->request('GET', '/2fa');
        self::assertResponseStatusCodeSame(404);
    }

    public function testThemeToggleIsStoredPerUser(): void
    {
        $this->client->request('POST', '/login', ['username' => 'admin', 'password' => 'secret']);
        $this->client->followRedirect();
        $this->client->request('GET', '/');
        $initial = (string) $this->client->getCrawler()->filter('html')->attr('data-theme');
        self::assertContains($initial, ['dark', 'light']);
        $next = 'dark' === $initial ? 'light' : 'dark';
        $token = $this->client->getCrawler()->filter('form.theme-toggle input[name="_theme_token"]')->attr('value');
        self::assertNotEmpty($token);

        $this->client->request('POST', '/theme', [
            '_theme_token' => $token,
            'theme' => $next,
            'return_to' => '/',
        ]);
        self::assertResponseRedirects('/');
        $this->client->request('GET', '/');
        self::assertSelectorExists('html[data-theme="'.$next.'"]');
    }
}
