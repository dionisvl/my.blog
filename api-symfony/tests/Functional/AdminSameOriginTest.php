<?php

declare(strict_types=1);

namespace App\Tests\Functional;

use App\Entity\Tag;
use Symfony\Component\HttpFoundation\Request;

final class AdminSameOriginTest extends DatabaseWebTestCase
{
    public function testForeignOriginIsRejected(): void
    {
        $this->client->loginUser($this->createAdminUser());

        foreach (['https://pets.example.test', 'null'] as $origin) {
            $this->client->request(Request::METHOD_POST, '/admin/tags/store', ['title' => 'Forged'], [], ['HTTP_ORIGIN' => $origin]);
            self::assertResponseStatusCodeSame(403);
        }

        $this->client->request(Request::METHOD_POST, '/admin/tags/store', ['title' => 'Forged'], [], [
            'HTTP_ORIGIN' => '',
            'HTTP_REFERER' => 'https://evil.example.test/page',
        ]);
        self::assertResponseStatusCodeSame(403);

        $this->client->request(Request::METHOD_POST, '/admin/tags/store', ['title' => 'Forged'], [], [
            'HTTP_ORIGIN' => 'http://localhost',
            'HTTP_SEC_FETCH_SITE' => 'same-site',
        ]);
        self::assertResponseStatusCodeSame(403);

        $this->em->clear();
        self::assertNull($this->em->getRepository(Tag::class)->findOneBy(['title' => 'Forged']));
    }

    public function testEncodedAdminPathIsStillChecked(): void
    {
        $this->client->loginUser($this->createAdminUser());

        foreach (['/%61dmin/tags/store', '/admin/%74ags/store', '//admin/tags/store'] as $path) {
            $this->client->request(Request::METHOD_POST, $path, ['title' => 'Encoded'], [], ['HTTP_ORIGIN' => 'https://pets.example.test']);
            self::assertContains($this->client->getResponse()->getStatusCode(), [403, 404], $path);
        }

        $this->em->clear();
        self::assertNull($this->em->getRepository(Tag::class)->findOneBy(['title' => 'Encoded']));
    }

    public function testRequestWithoutOriginOrRefererIsRejected(): void
    {
        $this->client->loginUser($this->createAdminUser());
        $this->client->setServerParameter('HTTP_ORIGIN', '');

        $this->client->request(Request::METHOD_POST, '/admin/tags/store', ['title' => 'NoOrigin']);

        self::assertResponseStatusCodeSame(403);
    }

    public function testSameOriginRefererIsAccepted(): void
    {
        $this->client->loginUser($this->createAdminUser());
        $this->client->setServerParameter('HTTP_ORIGIN', '');

        $this->client->request(Request::METHOD_POST, '/admin/tags/store', ['title' => 'ViaReferer'], [], [
            'HTTP_REFERER' => 'http://localhost/admin/tags/create',
        ]);

        self::assertResponseRedirects('/admin/tags/');
    }

    public function testLogoutNeedsToken(): void
    {
        $this->client->loginUser($this->createAdminUser());

        $this->client->request(Request::METHOD_GET, '/logout');
        $this->client->request(Request::METHOD_GET, '/admin/');
        self::assertResponseIsSuccessful();
    }

    public function testToggleRejectsGet(): void
    {
        $this->client->loginUser($this->createAdminUser());

        $this->client->request(Request::METHOD_GET, '/admin/comments/1/toggle');
        self::assertResponseStatusCodeSame(405);
    }
}
