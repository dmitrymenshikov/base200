<?php

declare(strict_types=1);

namespace App\Core\Exception;

final class CoreApiException extends \RuntimeException
{
    public function __construct(
        string $message,
        public readonly int $statusCode,
        public readonly string $errorCode = 'api_error',
    ) {
        parent::__construct($message, $statusCode);
    }
}
