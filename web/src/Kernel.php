<?php

declare(strict_types=1);

namespace App;

use Exception;
use Symfony\Bundle\FrameworkBundle\Kernel\MicroKernelTrait;
use Symfony\Component\Config\Loader\LoaderInterface;
use Symfony\Component\Config\Resource\FileResource;
use Symfony\Component\DependencyInjection\ContainerBuilder;
use Symfony\Component\HttpKernel\Kernel as BaseKernel;
use Symfony\Component\Routing\Loader\Configurator\RoutingConfigurator;

class Kernel extends BaseKernel
{
    use MicroKernelTrait;

    private const CONFIG_EXTS = '.{yaml}';

    public function __construct(string $environment, bool $debug)
    {
        parent::__construct($environment, $debug);
        // FPM, CLI and the backup cron must rehydrate Doctrine datetimes the
        // same way. Per-user timezones are display-only.
        if ('UTC' !== date_default_timezone_get()) {
            date_default_timezone_set('UTC');
        }
    }

    public function registerBundles(): iterable
    {
        /** @var array<class-string, array<string, bool>> $bundles */
        $bundles = require $this->getBundlesPath();
        foreach ($bundles as $class => $envs) {
            if ($envs[$this->environment] ?? $envs['all'] ?? false) {
                yield new $class();
            }
        }
    }

    public function getProjectDir(): string
    {
        return \dirname(__DIR__);
    }

    protected function configureContainer(ContainerBuilder $container, LoaderInterface $loader): void
    {
        $container->addResource(new FileResource($this->getBundlesPath()));
        $container->setParameter('container.dumper.inline_class_loader', true);
        $confDir = $this->getConfigDir();

        $loader->load($confDir.'/{packages}/*'.self::CONFIG_EXTS, 'glob');
        $loader->load($confDir.'/{packages}/'.$this->environment.'/*'.self::CONFIG_EXTS, 'glob');
        // Each domain owns one services file; a new section is added by
        // dropping in a file, never by editing a shared services.yaml.
        $loader->load($confDir.'/{domains}/*'.self::CONFIG_EXTS, 'glob');
        $loader->load($confDir.'/{domains}/'.$this->environment.'/*'.self::CONFIG_EXTS, 'glob');
    }

    protected function configureRoutes(RoutingConfigurator $routes): void
    {
        $confDir = $this->getConfigDir();
        $routes->import($confDir.'/{routes}/*.yaml');
        $routes->import($confDir.'/{routes}/'.$this->environment.'/*'.self::CONFIG_EXTS);
    }
}
