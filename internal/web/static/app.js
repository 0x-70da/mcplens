document.addEventListener("click", function (e) {
  if (e.target.id === "copy-payload") {
    navigator.clipboard.writeText(document.getElementById("payload").textContent);
    e.target.textContent = "Copied";
  }
});
