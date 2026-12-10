<?php

declare(strict_types=1);

namespace App\Tests\Unit\Article;

use App\Article\ArticleContract;
use App\Tests\Support\ContractFixtures;
use PHPUnit\Framework\TestCase;

/**
 * Keeps the PHP constants, the JSON Schema and the golden fixtures in sync.
 */
final class ArticleContractTest extends TestCase
{
    public function testPhpConstantsMatchTheJsonSchema(): void
    {
        $schema = self::schema();

        self::assertSame(ArticleContract::SCHEMA_VERSION, $schema['properties']['schema_version']['const']);
        self::assertSame(ArticleContract::LOCALES, $schema['properties']['locale']['enum']);
        self::assertSame(ArticleContract::MAX_BLOCKS, $schema['properties']['blocks']['maxItems']);
        self::assertSame(ArticleContract::BLOCK_TYPES, $schema['$defs']['block']['properties']['type']['enum']);
    }

    public function testEveryBlockTypeHasASchemaDefinitionAndAFixtureUsingIt(): void
    {
        $schema = self::schema();
        $definedTypes = [];

        foreach ($schema['$defs']['block']['oneOf'] as $branch) {
            $name = basename((string) $branch['$ref']);
            $definedTypes[] = $schema['$defs'][$name]['properties']['type']['const'];
        }

        self::assertEqualsCanonicalizing(ArticleContract::BLOCK_TYPES, $definedTypes);

        $usedTypes = [];

        foreach (ContractFixtures::validNames() as $name) {
            foreach (ContractFixtures::validDocument($name)['blocks'] as $block) {
                $usedTypes[] = $block['type'];
            }
        }

        foreach (ArticleContract::BLOCK_TYPES as $type) {
            self::assertContains($type, $usedTypes, \sprintf('No valid fixture exercises block type "%s".', $type));
        }
    }

    public function testRuAndEnFixturesShareTheSameBlockStructure(): void
    {
        $shape = static fn (array $document): array => array_map(
            static fn (array $block): string => $block['id'].':'.$block['type'],
            $document['blocks'],
        );

        self::assertSame(
            $shape(ContractFixtures::validDocument('cards-ru')),
            $shape(ContractFixtures::validDocument('cards-en')),
        );
    }

    /**
     * @return array<string, mixed>
     */
    private static function schema(): array
    {
        $schema = json_decode((string) file_get_contents(ContractFixtures::contractDir().'/schema.json'), true, 512, \JSON_THROW_ON_ERROR);
        \assert(\is_array($schema));

        return $schema;
    }
}
