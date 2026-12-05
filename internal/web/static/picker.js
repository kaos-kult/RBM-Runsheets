// Programme pickers on the deal page: choose from the list to add a tag,
// × to remove it. Each tag carries a hidden input, so Save sends the list.
// Without this script the list still works: the dropdown adds one per save.
document.querySelectorAll('fieldset.picker').forEach(function (box) {
  var field = box.dataset.field, list = box.querySelector('.picks'), sel = box.querySelector('select');
  sel.removeAttribute('name'); // the tags carry the values
  function names() {
    return Array.prototype.map.call(list.querySelectorAll('input'), function (i) { return i.value.toLowerCase(); });
  }
  function refresh() {
    var have = names();
    Array.prototype.forEach.call(sel.options, function (o) { o.disabled = o.value !== '' && have.indexOf(o.value.toLowerCase()) >= 0; });
  }
  function remove(btn) {
    var li = btn.closest('li'), next = li.nextElementSibling;
    li.remove();
    refresh();
    (next && next.querySelector('button.x') || sel).focus();
  }
  list.addEventListener('click', function (e) {
    var b = e.target.closest('button.x');
    if (b) remove(b);
  });
  sel.addEventListener('change', function () {
    var name = sel.value;
    if (!name || names().indexOf(name.toLowerCase()) >= 0) { sel.value = ''; return; }
    var li = document.createElement('li'), span = document.createElement('span'),
        input = document.createElement('input'), b = document.createElement('button');
    li.className = 'tag';
    span.textContent = name;
    input.type = 'hidden'; input.name = field; input.value = name;
    b.type = 'button'; b.className = 'x'; b.textContent = '×'; b.setAttribute('aria-label', 'Remove ' + name);
    li.append(span, input, b);
    list.insertBefore(li, list.querySelector('li.none'));
    sel.value = '';
    refresh();
  });
  refresh();
});
