<?php

declare(strict_types=1);

namespace App\Diagnostics\Controller;

use App\Core\CoreApi;
use App\Core\DomainName;
use App\Core\Exception\CoreApiException;
use App\Resource\AbstractPanelController;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;

/**
 * System settings form backed by PATCH /api/v1/system/config.
 *
 * HTML form names cannot contain dots (PHP turns them into underscores), so
 * every field has a flat `name` and an explicit `key` for the core API.
 */
final class SettingsController extends AbstractPanelController
{
    public function __construct(CoreApi $core)
    {
        parent::__construct($core);
    }

    /** @return array<string, array{key: string, label: string, type: string, hint?: string}> */
    private const FIELDS = [
        'panel_domain' => ['key' => 'panel.domain', 'label' => 'Домен панели', 'type' => 'text',
            'hint' => 'Имя хоста, например panel.example.com'],
        'updates_mirror' => ['key' => 'updates.mirror', 'label' => 'Зеркало обновлений', 'type' => 'text',
            'hint' => 'Полный URL зеркала (http/https) или оставьте поле пустым'],
        'updates_auto' => ['key' => 'updates.auto', 'label' => 'Автоматическое обновление', 'type' => 'checkbox',
            'hint' => 'Проверять зеркало раз в сутки и автоматически устанавливать новую подписанную версию'],
        'php_default' => ['key' => 'php.default', 'label' => 'PHP по умолчанию', 'type' => 'select',
            'hint' => 'Версия, которую получают новые сайты и пулы без явного выбора. Выбирается из установленных версий'],
        'api_remote' => ['key' => 'api.remote', 'label' => 'Удалённый API', 'type' => 'checkbox'],
        'api_bind' => ['key' => 'api.bind', 'label' => 'Адрес привязки API', 'type' => 'text',
            'hint' => 'IP-адрес или 0.0.0.0 / ::'],
        'api_port' => ['key' => 'api.port', 'label' => 'Порт API', 'type' => 'number'],
        'api_allowlist' => ['key' => 'api.allowlist', 'label' => 'Разрешённые адреса API', 'type' => 'list',
            'hint' => 'IP-адреса или CIDR через запятую'],
        'api_cors_origins' => ['key' => 'api.cors_origins', 'label' => 'Разрешённые источники CORS', 'type' => 'list',
            'hint' => 'Например: https://panel.example.com — несколько адресов через запятую'],
        'auth_token_ttl_hours' => ['key' => 'auth.token_ttl_hours', 'label' => 'TTL токена, часов', 'type' => 'number'],
        'metrics_interval' => ['key' => 'metrics.interval', 'label' => 'Интервал метрик, сек', 'type' => 'number'],
        'metrics_alert_cpu' => ['key' => 'metrics.alert_cpu', 'label' => 'Порог CPU, %', 'type' => 'number',
            'hint' => 'Если общая загрузка процессора превысит этот процент, на дашборде в блоке «Требует внимания» появится предупреждение. Сайты при этом не ограничиваются — это только сигнал'],
        'metrics_alert_memory' => ['key' => 'metrics.alert_memory', 'label' => 'Порог памяти, %', 'type' => 'number',
            'hint' => 'То же для оперативной памяти: предупреждение на дашборде, когда занято больше указанного процента'],
    ];

    #[Route('/settings', name: 'panel_settings', methods: ['GET', 'POST'])]
    public function index(Request $request): Response
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $result = $this->safeCall('GET', '/api/v1/system/config');
        $config = $result['data'];
        // Select fields get their options from the core, so the operator can
        // never type an arbitrary value into a fixed choice.
        $fields = self::FIELDS;
        $fields['php_default'] = $this->withPhpOptions($fields['php_default'], $this->configValue($config, 'php.default'));
        $values = [];
        foreach ($fields as $name => $field) {
            $values[$name] = $this->configValue($config, $field['key']);
        }

        if ('POST' === $request->getMethod()) {
            if (!$this->isCsrfTokenValid('settings', (string) $request->request->get('_token'))) {
                throw $this->createAccessDeniedException('Invalid CSRF token');
            }

            // Validate and normalise everything before sending anything, so a
            // typo in one field cannot leave the config half-updated.
            $changes = [];
            $errors = [];
            foreach ($fields as $name => $field) {
                if (!$request->request->has($name)) {
                    continue;
                }
                try {
                    $new = $this->normalize($name, $field, (string) $request->request->get($name));
                } catch (\InvalidArgumentException $e) {
                    $errors[] = $field['label'].': '.$e->getMessage();

                    continue;
                }
                $old = $this->configValue($config, $field['key']);
                if ($new !== $old) {
                    $changes[] = ['key' => $field['key'], 'value' => $new, 'old' => $old];
                }
            }
            if ([] !== $errors) {
                foreach ($errors as $error) {
                    $this->addFlash('error', $error);
                }

                return $this->redirectToRoute('panel_settings');
            }
            if ([] === $changes) {
                $this->addFlash('info', 'Изменений нет');

                return $this->redirectToRoute('panel_settings');
            }

            $applied = [];
            foreach ($changes as $change) {
                try {
                    $this->call('PATCH', '/api/v1/system/config', [
                        'key' => $change['key'], 'value' => $change['value'],
                    ]);
                    $applied[] = $change;
                } catch (CoreApiException $e) {
                    // The core only accepts one key per PATCH. Compensate the
                    // already applied keys to keep the operation atomic.
                    foreach (array_reverse($applied) as $done) {
                        try {
                            $this->call('PATCH', '/api/v1/system/config', [
                                'key' => $done['key'], 'value' => $done['old'],
                            ]);
                        } catch (CoreApiException) {
                            $this->addFlash('error', \sprintf('Не удалось откатить %s', $done['key']));
                        }
                    }
                    $this->addFlash('error', \sprintf('%s: %s', $change['key'], $e->getMessage()));

                    return $this->redirectToRoute('panel_settings');
                }
            }
            $this->addFlash('success', \sprintf('Количество изменённых настроек: %d', \count($applied)));

            return $this->redirectToRoute('panel_settings');
        }

        return $this->render('admin/settings.html.twig', [
            'active' => 'settings',
            'fields' => $fields,
            'values' => $values,
            'error' => $result['ok'] ? null : $result['error'],
        ]);
    }

    /**
     * Installed PHP versions become <select> options. The currently configured
     * version is kept even when it is missing from the registry, so a broken
     * install can still be repaired from the panel.
     *
     * @param array<string, mixed> $field
     * @return array<string, mixed>
     */
    private function withPhpOptions(array $field, string $current): array
    {
        $options = [];
        $versions = $this->safeCall('GET', '/api/v1/php/versions');
        foreach (\is_array($versions['data']) ? $versions['data'] : [] as $row) {
            if (!\is_array($row) || empty($row['installed'])) {
                continue;
            }
            $version = (string) ($row['version'] ?? '');
            if ('' === $version) {
                continue;
            }
            $options[$version] = $version.(!empty($row['is_default']) ? ' — сейчас по умолчанию' : '');
        }
        if ('' !== $current && !isset($options[$current])) {
            $options[$current] = $current.' — не установлена';
        }
        if ([] === $options) {
            $options[$current] = '' !== $current ? $current : 'нет установленных версий';
        }
        $field['options'] = $options;

        return $field;
    }

    /** @param array{key: string, label: string, type: string} $field */
    private function normalize(string $name, array $field, string $raw): string
    {
        $value = trim($raw);
        switch ($field['type']) {
            case 'checkbox':
                return \in_array($value, ['1', 'true', 'on', 'yes'], true) ? 'true' : 'false';
            case 'number':
                $numeric = (float) $value;
                if ('' === $value || !is_numeric($value)) {
                    throw new \InvalidArgumentException('нужно число');
                }
                $limits = [
                    'api_port' => [1, 65535], 'auth_token_ttl_hours' => [1, 8760],
                    'metrics_interval' => [1, 60], 'metrics_alert_cpu' => [1, 100],
                    'metrics_alert_memory' => [1, 100],
                ];
                if (isset($limits[$name]) && ($numeric < $limits[$name][0] || $numeric > $limits[$name][1])) {
                    throw new \InvalidArgumentException(\sprintf('диапазон %d–%d', $limits[$name][0], $limits[$name][1]));
                }

                return (string) $numeric;
            case 'select':
                $options = \is_array($field['options'] ?? null) ? $field['options'] : [];
                if (!\array_key_exists($value, $options)) {
                    throw new \InvalidArgumentException('выберите значение из списка');
                }

                return $value;
            case 'list':
                $items = array_values(array_filter(array_map('trim', explode(',', $value))));
                foreach ($items as $item) {
                    if ('api_allowlist' === $name && !$this->isNetwork($item)) {
                        throw new \InvalidArgumentException('ожидается IP или CIDR: '.$item);
                    }
                    if ('api_cors_origins' === $name && 1 !== preg_match('#^https?://[A-Za-z0-9.-]+(?::\d+)?$#', $item)) {
                        throw new \InvalidArgumentException('ожидается origin вида https://host: '.$item);
                    }
                }

                return implode(',', $items);
            case 'text':
            default:
                if ('panel_domain' === $name && '' !== $value) {
                    $value = DomainName::toAscii($value);
                    if (1 !== preg_match('/^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?$/', $value)) {
                        throw new \InvalidArgumentException('некорректное имя хоста');
                    }
                }
                if ('updates_mirror' === $name && '' !== $value
                    && 1 !== preg_match('#^https?://[A-Za-z0-9.-]+(?::\d+)?(?:/[^\s]*)?$#', $value)) {
                    throw new \InvalidArgumentException('ожидается URL http/https');
                }
                if ('php_default' === $name && '' !== $value && 1 !== preg_match('/^\d+\.\d+$/', $value)) {
                    throw new \InvalidArgumentException('ожидается версия вида 8.4');
                }
                if ('api_bind' === $name && '' !== $value && !\in_array($value, ['0.0.0.0', '::'], true)
                    && false === filter_var($value, FILTER_VALIDATE_IP)) {
                    throw new \InvalidArgumentException('ожидается IP-адрес');
                }

                return $value;
        }
    }

    private function isNetwork(string $value): bool
    {
        if (false !== filter_var($value, FILTER_VALIDATE_IP)) {
            return true;
        }
        $parts = explode('/', $value);
        if (2 !== \count($parts) || false === filter_var($parts[0], FILTER_VALIDATE_IP) || !ctype_digit($parts[1])) {
            return false;
        }
        $bits = (int) $parts[1];

        return false !== filter_var($parts[0], FILTER_VALIDATE_IP, FILTER_FLAG_IPV4)
            ? $bits <= 32
            : $bits <= 128;
    }

    /** @param array<string, mixed> $config */
    private function configValue(array $config, string $key): string
    {
        $field = [
            'panel.domain' => 'panel_domain', 'updates.mirror' => 'updates_mirror',
            'updates.auto' => 'updates_auto',
            'php.default' => 'php_default', 'api.remote' => 'api_remote',
            'api.bind' => 'api_bind', 'api.port' => 'api_port',
            'api.allowlist' => 'api_allowlist', 'api.cors_origins' => 'api_cors_origins',
            'auth.token_ttl_hours' => 'auth_token_ttl_hours', 'metrics.interval' => 'metrics_interval_seconds',
            'metrics.alert_cpu' => 'metrics_alert_cpu', 'metrics.alert_memory' => 'metrics_alert_memory',
        ][$key] ?? $key;
        $value = $config[$field] ?? '';
        if (\is_array($value)) {
            return implode(',', $value);
        }
        if (\is_bool($value)) {
            return $value ? 'true' : 'false';
        }

        return (string) $value;
    }
}
