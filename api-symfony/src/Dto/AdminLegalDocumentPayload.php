<?php

declare(strict_types=1);

namespace App\Dto;

use Symfony\Component\Serializer\Annotation\SerializedName;
use Symfony\Component\Validator\Constraints as Assert;

final class AdminLegalDocumentPayload
{
    public function __construct(
        #[Assert\NotBlank(normalizer: 'trim')]
        #[Assert\Length(max: 300)]
        public string $title,
        #[SerializedName('body_md')]
        #[Assert\NotBlank(normalizer: 'trim')]
        #[Assert\Length(max: 200000)]
        public string $bodyMd,
    ) {
    }
}
