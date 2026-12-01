<?php

declare(strict_types=1);

namespace App\Tests\Functional;

use App\Entity\Category;
use App\Entity\Post;
use App\Entity\Tag;
use App\Entity\User;
use PHPUnit\Framework\Attributes\DataProvider;
use Symfony\Component\HttpFoundation\Request;

final class AdminPostControllerTest extends DatabaseWebTestCase
{
    public static function providePostFormData(): iterable
    {
        yield 'published featured' => ['0', '1', '2024-01-02'];

        yield 'draft not featured' => ['1', '0', '2023-12-31'];
    }

    public static function provideAdminViews(): iterable
    {
        yield 'create view' => ['/admin/posts/create', 'admin_posts_store'];

        yield 'edit view' => ['/admin/posts/%d/edit', 'admin_posts_update'];
    }

    #[DataProvider('provideAdminViews')]
    public function testAdminViewsAreReachable(string $pathTemplate, string $routeName): void
    {
        $user = $this->createAdminUser();
        $category = $this->createCategory('UX', 'ux');
        $post = $this->createPost($user, $category, 'Edit Me', 'edit-me', false);

        $path = str_contains($pathTemplate, '%d')
            ? \sprintf($pathTemplate, (int) $post->getId())
            : $pathTemplate;

        $this->client->loginUser($user);
        $this->client->request(Request::METHOD_GET, $path);

        $this->assertResponseIsSuccessful();
        $this->assertSelectorExists('form');
        $routeParams = 'admin_posts_update' === $routeName && null !== $post->getId()
            ? ['id' => $post->getId()]
            : [];
        $action = self::getContainer()->get('router')->generate($routeName, $routeParams);
        $this->assertSelectorExists(\sprintf('form[action="%s"]', $action));
    }

    private function createCategory(string $title, string $slug): Category
    {
        $category = new Category();
        $this->setPrivate($category, 'title', $title);
        $this->setPrivate($category, 'slug', $slug);

        $this->em->persist($category);
        $this->em->flush();

        return $category;
    }

    private function createPost(
        User $user,
        Category $category,
        string $title,
        string $slug,
        bool $published = false,
    ): Post {
        $post = new Post();
        $post->setTitle($title);
        $post->setSlug($slug);
        $post->setContent('Content');
        $post->setDescription('Description');
        $post->setStatus($published);
        $post->setIsFeatured(false);
        $post->setAuthor($user);
        $post->setCategory($category);

        $this->em->persist($post);
        $this->em->flush();

        return $post;
    }

    #[DataProvider('providePostFormData')]
    public function testCreatePostViaAdminForm(string $status, string $isFeatured, string $date): void
    {
        $user = $this->createAdminUser();
        $category = $this->createCategory('Programming', 'programming');
        $tag = $this->createTag('Symfony', 'symfony');

        $this->client->loginUser($user);

        $title = 'New Post '.$date;

        $this->client->request(Request::METHOD_POST, '/admin/posts/store', [
            'title' => $title,
            'content' => 'Body text',
            'description' => 'Short description',
            'date' => $date,
            'category_id' => (string) $category->getId(),
            'status' => $status,
            'is_featured' => $isFeatured,
            'tags' => [$tag->getId()],
        ]);

        $this->assertResponseRedirects('/admin/posts/');

        $this->em->clear();
        $post = $this->em->getRepository(Post::class)->findOneBy(['title' => $title]);

        self::assertNotNull($post);
        self::assertSame($title, $post->getTitle());
        self::assertSame($date, $post->getCreatedAt()->format('Y-m-d'));
        self::assertSame(filter_var($status, \FILTER_VALIDATE_BOOLEAN), $post->getStatus());
        self::assertSame(filter_var($isFeatured, \FILTER_VALIDATE_BOOLEAN), $post->isFeatured());
        self::assertCount(1, $post->getTags());
    }

    public function testCreatePostWithImageStoresWebpAndKeepsOriginalPrivately(): void
    {
        $user = $this->createAdminUser();
        $category = $this->createCategory('Images', 'images');
        $this->client->loginUser($user);

        $im = imagecreatetruecolor(20, 10);

        if (false === $im) {
            throw new \RuntimeException('Failed to create image.');
        }

        $src = (string) tempnam(sys_get_temp_dir(), 'post').'.png';
        imagepng($im, $src);
        $file = new \Symfony\Component\HttpFoundation\File\UploadedFile($src, 'cover.png', 'image/png', null, true);

        $this->client->request(Request::METHOD_POST, '/admin/posts/store', [
            'title' => 'With cover', 'content' => 'Body', 'description' => 'D', 'date' => '2026-01-01',
            'category_id' => (string) $category->getId(), 'status' => '1', 'is_featured' => '0', 'tags' => [],
        ], ['image' => $file]);

        $this->assertResponseRedirects('/admin/posts/');
        $this->em->clear();
        $post = $this->em->getRepository(Post::class)->findOneBy(['title' => 'With cover']);
        self::assertNotNull($post);
        self::assertMatchesRegularExpression('/_[0-9a-f]{16}\.webp$/', $post->getImageFile());

        $storage = self::getContainer()->get(\App\Media\MediaStorage::class);
        self::assertTrue($storage->exists(\App\Media\Visibility::Public, 'uploads/'.$post->getImageFile()));
        self::assertTrue($storage->exists(\App\Media\Visibility::Private, 'originals/uploads/'.hash_file('sha256', $src).'.png'));
    }

    public function testCreatePostWithSvgImageIsRejectedWith422AndStoresNothing(): void
    {
        $user = $this->createAdminUser();
        $category = $this->createCategory('Rejected', 'rejected');
        $this->client->loginUser($user);

        $src = (string) tempnam(sys_get_temp_dir(), 'svg').'.svg';
        file_put_contents($src, '<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>');
        $file = new \Symfony\Component\HttpFoundation\File\UploadedFile($src, 'x.svg', 'image/svg+xml', null, true);

        $this->client->request(Request::METHOD_POST, '/admin/posts/store', [
            'title' => 'Svg cover', 'content' => 'Body', 'description' => 'D', 'date' => '2026-01-01',
            'category_id' => (string) $category->getId(), 'status' => '1', 'is_featured' => '0', 'tags' => [],
        ], ['image' => $file]);

        self::assertSame(422, $this->client->getResponse()->getStatusCode());
        $body = json_decode((string) $this->client->getResponse()->getContent(), true);
        self::assertSame('image', $body['errors'][0]['field']);
        $this->em->clear();
        self::assertNull($this->em->getRepository(Post::class)->findOneBy(['title' => 'Svg cover']));
    }

    public function testLegacyAdminCannotReuseAModularArticleSlug(): void
    {
        $user = $this->createAdminUser();
        $anchor = new Post();
        $anchor->setTitle('Modular')->setSlug('reserved-title')->setContent('')
            ->setAuthor($user)->markAsModularDraft('en');
        $this->em->persist($anchor);
        $this->em->flush();

        $this->client->loginUser($user);
        $this->client->request(Request::METHOD_POST, '/admin/posts/store', [
            'title' => 'Reserved Title',
            'content' => 'Legacy body',
            'description' => 'Legacy summary',
            'date' => '2024-01-01',
            'status' => '0',
            'is_featured' => '0',
        ]);

        $this->assertResponseStatusCodeSame(409);
        $this->em->clear();
        self::assertCount(1, $this->em->getRepository(Post::class)->findBy(['slug' => 'reserved-title']));
    }

    public function testEditOfModularArticleRedirectsToArticleEditor(): void
    {
        $user = $this->createAdminUser();
        $anchor = new Post();
        $anchor->setTitle('Modular')->setSlug('modular-edit')->setContent('')
            ->setAuthor($user)->markAsModularDraft('en');
        $this->em->persist($anchor);
        $this->em->flush();

        $this->client->loginUser($user);
        $this->client->request(Request::METHOD_GET, '/admin/posts/'.$anchor->getId().'/edit');

        $this->assertResponseRedirects('/admin/articles/'.$anchor->getId().'/en');
    }

    private function createTag(string $title, string $slug): Tag
    {
        $tag = new Tag();
        $tag->setTitle($title);
        $tag->setSlug($slug);

        $this->em->persist($tag);
        $this->em->flush();

        return $tag;
    }

    #[DataProvider('providePostFormData')]
    public function testUpdatePostViaAdminForm(string $status, string $isFeatured, string $date): void
    {
        $user = $this->createAdminUser();
        $category = $this->createCategory('Tech', 'tech');
        $tag = $this->createTag('PHP', 'php');
        $post = $this->createPost($user, $category, 'Old Title', 'old-title');

        $this->client->loginUser($user);

        $newTitle = 'Updated '.$date;

        $this->client->request(Request::METHOD_POST, '/admin/posts/'.$post->getId().'/update', [
            'title' => $newTitle,
            'content' => 'Updated content',
            'description' => 'Updated description',
            'date' => $date,
            'category_id' => (string) $category->getId(),
            'status' => $status,
            'is_featured' => $isFeatured,
            'tags' => [$tag->getId()],
        ]);

        $this->assertResponseRedirects('/admin/posts/');

        $this->em->clear();
        $updated = $this->em->getRepository(Post::class)->find($post->getId());

        self::assertNotNull($updated);
        self::assertSame($newTitle, $updated->getTitle());
        self::assertSame($date, $updated->getCreatedAt()->format('Y-m-d'));
        self::assertSame(filter_var($status, \FILTER_VALIDATE_BOOLEAN), $updated->getStatus());
        self::assertSame(filter_var($isFeatured, \FILTER_VALIDATE_BOOLEAN), $updated->isFeatured());
        self::assertCount(1, $updated->getTags());
    }

    public function testOpenPostPage(): void
    {
        $user = $this->createAdminUser();
        $category = $this->createCategory('PHP', 'php');
        $post = $this->createPost($user, $category, 'Public Post', 'public-post', false);

        $this->client->request(Request::METHOD_GET, '/post/'.$post->getSlug());

        $this->assertResponseIsSuccessful();
        self::assertStringContainsString('Public Post', $this->client->getResponse()->getContent());
    }

    public function testDeletePostViaAdminForm(): void
    {
        $user = $this->createAdminUser();
        $category = $this->createCategory('DevOps', 'devops');
        $post = $this->createPost($user, $category, 'To Delete', 'to-delete');
        $postId = $post->getId();

        self::assertNotNull($postId);
        $this->client->loginUser($user);

        $this->client->request(Request::METHOD_POST, '/admin/posts/'.$postId.'/delete');

        $this->assertResponseRedirects('/admin/posts/');

        $this->em->clear();
        $deleted = $this->em->getRepository(Post::class)->find($postId);
        self::assertNull($deleted);
    }

    public function testEditedPostAppearsOnHomeAndShowPages(): void
    {
        $user = $this->createAdminUser();
        $category = $this->createCategory('Site', 'site');

        $this->client->loginUser($user);

        $this->client->request(Request::METHOD_POST, '/admin/posts/store', [
            'title' => 'Original Title',
            'content' => 'Initial content',
            'description' => 'Initial description',
            'date' => '2024-02-01',
            'category_id' => (string) $category->getId(),
            'status' => '0',
            'is_featured' => '0',
        ]);

        $this->assertResponseRedirects('/admin/posts/');

        $this->em->clear();
        $post = $this->em->getRepository(Post::class)->findOneBy(['title' => 'Original Title']);
        self::assertNotNull($post);

        $postId = $post->getId();
        self::assertNotNull($postId);

        $this->client->request(Request::METHOD_POST, '/admin/posts/'.$postId.'/update', [
            'title' => 'Updated Title',
            'content' => 'Updated content',
            'description' => 'Updated description',
            'date' => '2024-02-02',
            'category_id' => (string) $category->getId(),
            'status' => '0',
            'is_featured' => '0',
        ]);

        $this->assertResponseRedirects('/admin/posts/');

        $this->em->clear();
        $updated = $this->em->getRepository(Post::class)->find($postId);
        self::assertNotNull($updated);

        $this->client->request(Request::METHOD_GET, '/');
        $this->assertResponseIsSuccessful();
        self::assertStringContainsString('Updated Title', $this->client->getResponse()->getContent());

        $this->client->request(Request::METHOD_GET, '/post/'.$updated->getSlug());
        $this->assertResponseIsSuccessful();
        self::assertStringContainsString('Updated Title', $this->client->getResponse()->getContent());
    }
}
