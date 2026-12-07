/**
 * fas - filled heart, liked state.
 * far - empty heart.
 * @type {Likes}
 */
class Likes {
  static toggle(element, event) {
    event.preventDefault();
    let post_id = element.dataset.post_id;
    let response = request("/api/postlike/" + post_id, "POST", {});

    response.then(data => {
      if (data.status === "ok") {
        if (data.data === "liked") {
          this.like(post_id);
        } else if (data.data === "unliked") {
          this.unlike(post_id);
        }
      }
    });
  }

  static like(post_id) {
    let like_button_count = document.querySelector(
      "a[data-post_id='" + post_id + "'] .like_button_count"
    );
    like_button_count.innerHTML = parseInt(like_button_count.innerHTML) + 1;

    let heart = document.querySelector(
      "a[data-post_id='" + post_id + "'] .fa-heart"
    );
    heart.classList.replace("far", "fas");
  }

  static unlike(post_id) {
    let like_button_count = document.querySelector(
      "a[data-post_id='" + post_id + "'] .like_button_count"
    );
    like_button_count.innerHTML = parseInt(like_button_count.innerHTML) - 1;

    let heart = document.querySelector(
      "a[data-post_id='" + post_id + "'] .fa-heart"
    );
    heart.classList.replace("fas", "far");
  }
}

globalThis.Likes = Likes;

function request(url, method, payload) {
  return fetch(url, {
    method: method,
    body: JSON.stringify(payload),
    headers: new Headers({
      Accept: "application/json",
      "Content-type": "application/json",
    }),
  })
    .then(r => r.json())
    .catch(() => {
      return { status: "error", data: "request failed" };
    });
}

// Anti-bot counter
let ct = 0;

function count_keyup() {
  const elements = document.getElementsByClassName("countMe");
  for (let i = 0; i < elements.length; i++) {
    elements[i].value = ++ct;
  }
}

globalThis.count_keyup = count_keyup;

function toggleMenu() {
  const hidden = document
    .getElementById("navbarMenu")
    ?.classList.toggle("hidden");
  document
    .querySelector('[aria-controls="navbarMenu"]')
    ?.setAttribute("aria-expanded", String(!hidden));
}

globalThis.toggleMenu = toggleMenu;

// Delegated handlers instead of inline on*="" attributes, which the CSP blocks.
document.addEventListener("click", event => {
  const like = event.target.closest("[data-like]");
  if (like) return Likes.toggle(like, event);
  if (event.target.closest("[data-menu-toggle]")) return toggleMenu();
  if (event.target.closest("[data-history-back]")) history.back();
});
document.addEventListener("keyup", event => {
  if (event.target.closest?.("[data-count-keyup]")) count_keyup();
});
document.addEventListener("change", event => {
  if (event.target.matches?.("select[data-autosubmit]"))
    event.target.form?.submit();
});
