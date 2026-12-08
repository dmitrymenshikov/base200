<?php

declare(strict_types=1);

namespace App\Tests\Functional;

use App\Tests\Support\StubCoreApi;
use Symfony\Bundle\FrameworkBundle\KernelBrowser;
use Symfony\Bundle\FrameworkBundle\Test\WebTestCase;

final class ServicePortTest extends WebTestCase
{
    private KernelBrowser $client;

    protected function setUp(): void
    {
        parent::setUp();
        \putenv('DEFAULT_URI=http://127.0.0.1:8080');
        $this->client = static::createClient();
        $core = static::getContainer()->get('App\\Core\\CoreApi');
        self::assertInstanceOf(StubCoreApi::class, $core);
        $service = ['name' => 'redis', 'port' => 6379, 'memory_mb' => 256, 'bind' => '127.0.0.1'];
        StubCoreApi::$responses = [
            '/api/v1/services/redis' => $service,
            '/api/v1/system/config' => ['api_remote' => false, 'api_port' => 8443],
            '/api/v1/services' => [$service],
        ];
        $this->client->request('POST', '/login', ['username' => 'admin', 'password' => 'secret']);
        self::assertResponseRedirects();
    }

    protected function tearDown(): void
    {
        \putenv('DEFAULT_URI');
        parent::tearDown();
    }

    public function testServiceFormShowsOccupiedPorts(): void
    {
        $this->client->request('GET', '/r/services/redis/edit');
        self::assertResponseIsSuccessful();
        self::assertStringContainsString('8080 (веб-панель)', (string) $this->client->getResponse()->getContent());
    }

    public function testPanelPortCannotBeGivenToService(): void
    {
        $this->client->request('GET', '/r/services/redis/edit');
        $token = $this->client->getCrawler()->filter('input[name="_token"]')->attr('value');
        self::assertNotEmpty($token);

        StubCoreApi::$calls = [];
        $this->client->request('POST', '/r/services/redis/edit', [
            '_token' => $token,
            'port' => '8080',
            'memory_mb' => '256',
            'bind' => '127.0.0.1',
        ]);

        self::assertResponseIsSuccessful();
        self::assertStringContainsString('Порт 8080 уже занят: веб-панель', (string) $this->client->getResponse()->getContent());
        foreach (StubCoreApi::$calls as $call) {
            self::assertNotSame('PATCH', $call['method'], 'No config change may be sent on a port collision');
        }
    }
}
