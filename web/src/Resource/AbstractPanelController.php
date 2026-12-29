<?php

declare(strict_types=1);

namespace App\Resource;

use App\Core\CoreApi;
use App\Core\DomainName;
use App\Core\Exception\CoreApiException;
use App\Security\Model\PanelUser;
use Symfony\Bundle\FrameworkBundle\Controller\AbstractController;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\Security\Core\User\UserInterface;

abstract class AbstractPanelController extends AbstractController
{
    public function __construct(protected readonly CoreApi $core)
    {
    }

    protected function operator(): ?PanelUser
    {
        $user = $this->getUser();
        if (!$user instanceof PanelUser) {
            return null;
        }

        return $user;
    }

    /**
     * Round-trips that wait for certbot (issue/renew/revoke) may take minutes,
     * so they must not use the four-second interactive read timeout.
     */
    private const LONG_READ_TIMEOUT = 600;

    /** @return array<string, mixed> */
    protected function call(string $method, string $path, ?array $body = null, int $readTimeout = 4): array
    {
        $token = $this->operator()?->coreToken;

        return $this->core->request($method, $path, $body, $token, 3, $readTimeout);
    }

    /** @return array<string, mixed> */
    protected function callLong(string $method, string $path, ?array $body = null): array
    {
        return $this->call($method, $path, $body, self::LONG_READ_TIMEOUT);
    }

    /** @return array<string, mixed> */
    protected function safeCall(string $method, string $path, ?array $body = null): array
    {
        try {
            return ['ok' => true, 'data' => $this->call($method, $path, $body)];
        } catch (CoreApiException $e) {
            return ['ok' => false, 'error' => $e->getMessage(), 'data' => []];
        }
    }

    /**
     * Builds a <select> map from a core API list so operators never type IDs.
     * A down API simply yields an empty map - the form still renders.
     *
     * @param string|array<int, string> $labelKey
     * @param array<string, mixed>|null $filter
     * @return array<string, string>
     */
    protected function options(string $path, string $valueKey, string|array $labelKey, ?array $filter = null, ?array &$flags = null): array
    {
        $flags = [];
        $result = $this->safeCall('GET', $path);
        $rows = $result['ok'] && \is_array($result['data']) && array_is_list($result['data'])
            ? $result['data'] : [];
        $options = [];
        foreach ($rows as $row) {
            if (!\is_array($row)) {
                continue;
            }
            if (null !== $filter) {
                foreach ($filter as $key => $expected) {
                    if (($row[$key] ?? null) !== $expected) {
                        continue 2;
                    }
                }
            }
            $key = (string) ($row[$valueKey] ?? '');
            if ('' === $key) {
                continue;
            }
            // Used by the PHP version selector: EOL options must be marked so
            // the "eol_confirmed" checkbox only appears when one is selected.
            if ('eol' === ($row['status'] ?? '')) {
                $flags[$key] = true;
            }
            $keys = \is_array($labelKey) ? $labelKey : [$labelKey];
            $labels = [];
            foreach ($keys as $field) {
                $part = $row[$field] ?? null;
                if (null !== $part && '' !== $part && !\is_array($part)) {
                    $labels[] = '/api/v1/sites' === $path
                        ? DomainName::toUnicode((string) $part)
                        : (string) $part;
                }
            }
            $options[$key] = [] === $labels ? $key : implode(' · ', $labels);
        }

        return $options;
    }

    /**
     * The operator's own hosting permission and usage from the core. An empty
     * array (API down) means "no extra rights": callers must not assume more.
     *
     * @return array<string, mixed>
     */
    protected function myQuotas(): array
    {
        $result = $this->safeCall('GET', '/api/v1/me/quotas');

        return $result['ok'] && \is_array($result['data']) ? $result['data'] : [];
    }

    /**
     * Explicitly hidden fields never reach a non-admin form (the site owner is
     * always the operator in that case, and the core enforces it anyway).
     *
     * @param array<string, mixed> $definition
     * @return array<string, mixed>
     */
    protected function withOptions(array $definition): array
    {
        $isAdmin = $this->isGranted('ROLE_ADMIN');
        foreach ($definition['fields'] ?? [] as $index => $field) {
            if (!empty($field['admin_only']) && !$isAdmin) {
                unset($definition['fields'][$index]);
                continue;
            }
            if (empty($field['options_api'])) {
                continue;
            }
            $spec = $field['options_api'];
            $flags = [];
            $definition['fields'][$index]['options'] = $this->options(
                (string) $spec['path'],
                (string) ($spec['value'] ?? 'id'),
                $spec['label'] ?? 'name',
                $spec['filter'] ?? null,
                $flags,
            );
            $definition['fields'][$index]['option_eol'] = $flags;
        }

        return $definition;
    }
}
